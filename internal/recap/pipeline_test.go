package recap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gurpreetsingh/afterglow/internal/store"
	"github.com/gurpreetsingh/afterglow/internal/web"
)

// fakeStore is the database, offline.
//
// It exists because the alternative is a pipeline whose only test needs
// Postgres, and a recap generator that is only exercised when somebody has a
// database running is one that is not exercised. The store's own SQL is tested
// against a real Postgres in internal/store; what is tested here is the ORDER
// the pipeline does things in, which is where the cost caps and the provenance
// gates live.
type fakeStore struct {
	fx *llmFixture

	channels     []store.Channel
	recap        store.Recap
	beginErr     error
	beginCalls   int
	optedOut     map[string]bool
	yanked       map[int64]bool
	missing      map[int64]bool
	saved        []store.RecapQuote
	savedRecap   store.Recap
	saveCalls    int
	failedCause  string
	candidateErr error
}

func newFakeStore(t *testing.T) *fakeStore {
	t.Helper()
	fx := loadLLMFixture(t)
	return &fakeStore{
		fx: fx,
		channels: []store.Channel{{
			ID: 1, Platform: "bmiss", PlatformChannelID: "anaya",
			DisplayName: "anaya", Slug: "anaya", Timezone: "UTC",
			Watched: true, SessionGap: 45 * time.Minute,
		}},
		recap: store.Recap{
			ID: 7, ChannelID: 1, SessionID: 1, LocalDate: fx.Target.Date,
			Ordinal: 1, State: "pending", Visibility: "unlisted",
		},
		optedOut: map[string]bool{},
		yanked:   map[int64]bool{},
		missing:  map[int64]bool{},
	}
}

func (s *fakeStore) WatchedChannels(context.Context) ([]store.Channel, error) {
	return s.channels, nil
}

func (s *fakeStore) BeginRecap(_ context.Context, sessionID int64, _ time.Time, _ int) (store.Recap, error) {
	s.beginCalls++
	if s.beginErr != nil {
		return store.Recap{}, s.beginErr
	}
	r := s.recap
	r.SessionID = sessionID
	return r, nil
}

func (s *fakeStore) SessionOrdinal(context.Context, int64, int64) (int, int, error) {
	return s.fx.Target.Ordinal, s.fx.Captured, nil
}

func (s *fakeStore) RecapCandidates(_ context.Context, _ int64, minAuthorMessages int) ([]store.Message, error) {
	if s.candidateErr != nil {
		return nil, s.candidateErr
	}
	counts := map[string]int{}
	for _, m := range s.fx.Messages {
		counts[m.AuthorKey]++
	}
	var out []store.Message
	for _, m := range s.fx.Messages {
		if !m.Quotable() || s.optedOut[m.AuthorKey] || counts[m.AuthorKey] < minAuthorMessages {
			continue
		}
		out = append(out, m)
	}
	return out, nil
}

func (s *fakeStore) YankedMessageIDs(_ context.Context, _ int64) (map[int64]bool, error) {
	return s.yanked, nil
}

func (s *fakeStore) AuthorHistory(context.Context, int64, int) ([]store.AuthorSession, error) {
	return s.fx.History, nil
}

// SessionAttendance is the unthresholded presence roll-up: every author who
// said anything creditable tonight, which is a larger set than the candidates.
func (s *fakeStore) SessionAttendance(_ context.Context, sessionID int64) ([]store.AuthorSession, error) {
	counts := map[string]int{}
	handles := map[string]string{}
	for _, m := range s.fx.Messages {
		if m.AuthorKey == "" || s.optedOut[m.AuthorKey] {
			continue
		}
		counts[m.AuthorKey]++
		handles[m.AuthorKey] = m.AuthorHandle
	}
	var out []store.AuthorSession
	for _, key := range sortedKeys(counts) {
		out = append(out, store.AuthorSession{
			AuthorKey:      key,
			DisplayHandle:  handles[key],
			SessionID:      sessionID,
			SessionOrdinal: s.fx.Target.Ordinal,
			SessionDate:    s.fx.Target.Date,
			MessageCount:   counts[key],
		})
	}
	return out, nil
}

func (s *fakeStore) IsOptedOut(_ context.Context, _, authorKey string, _ int64) (bool, error) {
	return s.optedOut[authorKey], nil
}

func (s *fakeStore) MessageByID(_ context.Context, id int64) (store.Message, error) {
	if s.missing[id] {
		return store.Message{}, store.ErrNotFound
	}
	for _, m := range s.fx.Messages {
		if m.ID == id {
			return m, nil
		}
	}
	return store.Message{}, store.ErrNotFound
}

func (s *fakeStore) SaveRecap(_ context.Context, r store.Recap, quotes []store.RecapQuote) error {
	s.saveCalls++
	s.savedRecap = r
	s.saved = quotes
	return nil
}

func (s *fakeStore) FailRecap(_ context.Context, _ int64, cause string) error {
	s.failedCause = cause
	return nil
}

// countingSelector records whether the model was called at all. Half the
// contract of this pipeline is about NOT calling it.
type countingSelector struct {
	inner Selector
	calls int
}

func (c *countingSelector) Select(ctx context.Context, req Request) (Selection, Usage, error) {
	c.calls++
	return c.inner.Select(ctx, req)
}

func pipelineDeps(s *fakeStore) (Deps, *countingSelector) {
	sel := &countingSelector{inner: NewFixtureSelector(llmDir)}
	return Deps{
		Store:    s,
		Selector: sel,
		Hostile:  NewFixtureHostileReader(hostileDir),
		Now:      func() time.Time { return s.fx.Target.Date },
		// MinAuthorMessages is 1 here so the candidate set matches the one the
		// recorded responses were recorded against. The floor is a tuning knob,
		// not a safety property; the safety properties are all downstream.
		Limits:  Limits{MaxWatchedChannels: 50, MaxRecapsPerDay: 50, MinAuthorMessages: 1},
		Weights: DefaultWeights(),
		Config:  DefaultConfig(),
		Model:   SelectionModel,
	}, sel
}

// TestGenerateRecapEndToEnd drives the whole thing offline and checks the page
// it produced, quote by quote, against the messages it claims to quote.
func TestGenerateRecapEndToEnd(t *testing.T) {
	s := newFakeStore(t)
	deps, sel := pipelineDeps(s)

	id, err := GenerateRecap(t.Context(), deps, 1)
	if err != nil {
		t.Fatalf("generating: %v", err)
	}
	if id != s.recap.ID {
		t.Fatalf("returned recap id %d, want %d", id, s.recap.ID)
	}
	if sel.calls != 1 {
		t.Fatalf("made %d selection calls, want exactly 1 batched call", sel.calls)
	}
	if s.saveCalls != 1 {
		t.Fatalf("saved %d times", s.saveCalls)
	}
	if s.failedCause != "" {
		t.Fatalf("a successful run recorded a failure: %s", s.failedCause)
	}

	byID := map[int64]store.Message{}
	for _, m := range s.fx.Messages {
		byID[m.ID] = m
	}
	slots := map[string]int{}
	for _, q := range s.saved {
		slots[q.Slot]++
		m, ok := byID[q.MessageID]
		if !ok {
			t.Fatalf("quote of message %d, which does not exist", q.MessageID)
		}
		if q.Text != m.Text {
			t.Errorf("quote of message %d is not what the message says", q.MessageID)
		}
		if q.AuthorHandle != m.AuthorHandle || q.AuthorKey != m.AuthorKey {
			t.Errorf("quote of message %d is attributed to the wrong person", q.MessageID)
		}
		if !q.SentAt.Equal(m.SentAt) {
			t.Errorf("quote of message %d carries the wrong send time", q.MessageID)
		}
		if len(q.TextSHA256) != 32 {
			t.Errorf("quote of message %d has no usable hash", q.MessageID)
		}
	}
	if slots["message_of_the_night"] != 1 {
		t.Errorf("got %d messages of the night, want 1", slots["message_of_the_night"])
	}
	if slots["wall"] < 3 {
		t.Errorf("only %d wall quotes survived", slots["wall"])
	}

	if s.savedRecap.Model != SelectionModel {
		t.Errorf("recap records model %q", s.savedRecap.Model)
	}
	if len(s.savedRecap.CandidateSetSHA) != 32 || len(s.savedRecap.SystemPromptSHA) != 32 {
		t.Error("the audit trail is missing a hash")
	}
	if s.savedRecap.InputTokens == 0 {
		t.Error("no token usage was recorded")
	}
}

// TestHostileReadDropsWhatItRefuses proves layer 3 actually reaches the page.
//
// The recorded review calls one wall entry ambiguous and two affectionate trash
// talk. The ambiguous one must not be stored; the two from long-standing
// regulars must be, and only on the wall.
func TestHostileReadDropsWhatItRefuses(t *testing.T) {
	s := newFakeStore(t)
	deps, _ := pipelineDeps(s)
	if _, err := GenerateRecap(t.Context(), deps, 1); err != nil {
		t.Fatal(err)
	}

	stored := map[string]store.RecapQuote{}
	for _, q := range s.saved {
		stored[q.Text] = q
	}
	if _, ok := stored["i mean it was fine i guess"]; ok {
		t.Error("an ambiguous message reached the page; ambiguity resolves toward dropping")
	}
	trash, ok := stored["get destroyed lmao"]
	if !ok {
		t.Fatal("affectionate trash talk from a twenty-stream regular was dropped")
	}
	if trash.Slot != "wall" {
		t.Errorf("affectionate trash talk landed in slot %q", trash.Slot)
	}
	if trash.HostileVerdict != string(VerdictAffectionateTrashTalk) {
		t.Errorf("stored verdict is %q", trash.HostileVerdict)
	}
	if motn := stored["watching you improve week to week is the whole appeal for me"]; motn.Slot != "message_of_the_night" {
		t.Errorf("the chosen message of the night is in slot %q", motn.Slot)
	}
}

// TestYankedMessageIsNeverOfferedToTheModelAgain.
//
// A yank means "never publish this again", and the selection is deterministic:
// re-offered, it is re-picked, and SaveRecap then refuses the entire
// transaction after both model calls have been paid for. That turns one removal
// into a recap that can never be regenerated. S1 has to drop it first, so the
// model is never shown the message and cannot pick it.
func TestYankedMessageIsNeverOfferedToTheModelAgain(t *testing.T) {
	baseline := newFakeStore(t)
	depsBaseline, _ := pipelineDeps(baseline)
	if _, err := GenerateRecap(t.Context(), depsBaseline, 1); err != nil {
		t.Fatal(err)
	}
	if len(baseline.saved) == 0 {
		t.Fatal("the baseline run stored nothing")
	}
	pulled := baseline.saved[0].MessageID

	s := newFakeStore(t)
	s.yanked[pulled] = true
	deps, sel := pipelineDeps(s)

	// The candidate set has changed, so the recorded selection no longer
	// matches; what is being asserted is what the model was SHOWN.
	var sent map[string]Candidate
	deps.Selector = &capturingSelector{inner: sel, onRequest: func(req Request) { sent = req.Sent }}
	_, _ = GenerateRecap(t.Context(), deps, 1)

	if sent == nil {
		t.Fatal("no request was assembled; this test cannot see what was sent")
	}
	for id, c := range sent {
		if c.MessageID == pulled {
			t.Fatalf("yanked message %d was offered to the model again as %s", pulled, id)
		}
	}
}

type capturingSelector struct {
	inner     Selector
	onRequest func(Request)
}

func (c *capturingSelector) Select(ctx context.Context, req Request) (Selection, Usage, error) {
	c.onRequest(req)
	return c.inner.Select(ctx, req)
}

// TestStandingIsTemplatedFromIntegers pins that the copy beside a quote comes
// from StandingText and never from the model.
func TestStandingIsTemplatedFromIntegers(t *testing.T) {
	s := newFakeStore(t)
	deps, _ := pipelineDeps(s)
	if _, err := GenerateRecap(t.Context(), deps, 1); err != nil {
		t.Fatal(err)
	}

	allowed := map[string]bool{"": true}
	for _, sig := range s.fx.Signals {
		allowed[StandingText(BadgeFor(sig, s.fx.Tier))] = true
	}
	for _, q := range s.saved {
		if !allowed[q.Standing] {
			t.Errorf("quote of message %d carries standing %q, which StandingText never produces",
				q.MessageID, q.Standing)
		}
	}
}

// TestChannelPrefilterConfigIsActuallyApplied.
//
// channels.prefilter_config is the calibration mechanism PROJECT.md 6.3 calls
// for, and the case it exists for is an incident: an operator adds a deny term,
// regenerates, and has to be able to trust that the term took. A config that is
// loaded and ignored is worse than one that does not exist, because it reads as
// a control that is working.
func TestChannelPrefilterConfigIsActuallyApplied(t *testing.T) {
	s := newFakeStore(t)
	var denied string
	for _, m := range s.fx.Messages {
		if m.Quotable() && len(m.Text) > 12 {
			denied = m.Text
			break
		}
	}
	if denied == "" {
		t.Fatal("the fixture has no message long enough to deny")
	}
	term, err := json.Marshal(map[string]any{"extra_deny_terms": []string{denied}})
	if err != nil {
		t.Fatal(err)
	}
	s.channels[0].PrefilterConfig = term

	deps, sel := pipelineDeps(s)
	var sent map[string]Candidate
	deps.Selector = &capturingSelector{inner: sel, onRequest: func(req Request) { sent = req.Sent }}
	_, _ = GenerateRecap(t.Context(), deps, 1)

	if sent == nil {
		t.Fatal("no request was assembled; this test cannot see what was sent")
	}
	for id, c := range sent {
		if c.Text == denied {
			t.Fatalf("%s survived the channel's own deny term: %q", id, denied)
		}
	}
}

// TestUnparseableChannelConfigFailsTheRecap. Silently ignoring it would run the
// room on settings nobody chose, which is the outcome ConfigFromJSON's own
// contract forbids.
func TestUnparseableChannelConfigFailsTheRecap(t *testing.T) {
	s := newFakeStore(t)
	s.channels[0].PrefilterConfig = []byte(`{"buckets": "twelve"}`)
	deps, sel := pipelineDeps(s)

	if _, err := GenerateRecap(t.Context(), deps, 1); err == nil {
		t.Fatal("a malformed channel config generated a recap anyway")
	}
	if sel.calls != 0 {
		t.Error("the model was called with a config that does not parse")
	}
	if s.failedCause == "" {
		t.Error("the refusal was not recorded on the recap row")
	}
}

// TestChannelCapIsCheckedBeforeAnyWork.
//
// The cap is the first thing that happens, before the recap row is even
// reserved. A cost cap checked after the work has started is a number in a doc.
func TestChannelCapIsCheckedBeforeAnyWork(t *testing.T) {
	s := newFakeStore(t)
	s.channels = append(s.channels, store.Channel{ID: 2, Platform: "bmiss", PlatformChannelID: "other", Watched: true})
	deps, sel := pipelineDeps(s)
	deps.Limits.MaxWatchedChannels = 1

	if _, err := GenerateRecap(t.Context(), deps, 1); !errors.Is(err, ErrChannelCapExceeded) {
		t.Fatalf("err = %v, want ErrChannelCapExceeded", err)
	}
	if s.beginCalls != 0 {
		t.Error("budget was spent after the channel cap had already failed")
	}
	if sel.calls != 0 {
		t.Error("the model was called with the channel cap exceeded")
	}
}

// TestUnwatchedChannelNeverReachesTheModel: a session belonging to a channel
// nobody is paying for is a reason not to spend money, not a data error.
func TestUnwatchedChannelNeverReachesTheModel(t *testing.T) {
	s := newFakeStore(t)
	s.channels[0].ID = 99
	deps, sel := pipelineDeps(s)

	if _, err := GenerateRecap(t.Context(), deps, 1); !errors.Is(err, ErrChannelNotWatched) {
		t.Fatalf("err = %v, want ErrChannelNotWatched", err)
	}
	if sel.calls != 0 {
		t.Error("the model was called for an unwatched channel")
	}
	if s.failedCause == "" {
		t.Error("the refusal was not recorded on the recap row")
	}
}

// TestExhaustedBudgetReturnsBeforeTheModelCall.
func TestExhaustedBudgetReturnsBeforeTheModelCall(t *testing.T) {
	s := newFakeStore(t)
	s.beginErr = store.ErrRecapBudgetExhausted
	deps, sel := pipelineDeps(s)

	if _, err := GenerateRecap(t.Context(), deps, 1); !errors.Is(err, store.ErrRecapBudgetExhausted) {
		t.Fatalf("err = %v, want the budget error", err)
	}
	if sel.calls != 0 {
		t.Error("the model was called with the day's budget already spent")
	}
	if s.saveCalls != 0 {
		t.Error("something was saved after the budget was exhausted")
	}
}

// TestThinSessionDeclinesWithoutAModelCall.
//
// A three-quote recap from a dead stream is sadder than no recap. Declining is
// the product working, and it costs nothing because it happens first.
func TestThinSessionDeclinesWithoutAModelCall(t *testing.T) {
	s := newFakeStore(t)
	s.fx.Messages = s.fx.Messages[:10]
	deps, sel := pipelineDeps(s)

	_, err := GenerateRecap(t.Context(), deps, 1)
	if !errors.Is(err, ErrTooThin) {
		t.Fatalf("err = %v, want ErrTooThin", err)
	}
	if sel.calls != 0 {
		t.Error("the model was called for a session too thin to recap")
	}
	if s.saveCalls != 0 {
		t.Error("a too-thin session still produced a stored recap")
	}
	if s.failedCause == "" {
		t.Error("the decline was not recorded; a failed recap is a logged failure")
	}
}

// TestAlreadyPublishedRecapIsNotRegenerated stops a silent rewrite of a page
// somebody has already shared.
func TestAlreadyPublishedRecapIsNotRegenerated(t *testing.T) {
	s := newFakeStore(t)
	s.recap.State = "ready"
	deps, sel := pipelineDeps(s)

	if _, err := GenerateRecap(t.Context(), deps, 1); !errors.Is(err, ErrRecapAlreadyPublished) {
		t.Fatalf("err = %v, want ErrRecapAlreadyPublished", err)
	}
	if sel.calls != 0 {
		t.Error("a published recap was regenerated")
	}
}

// TestAnOptOutArrivingMidGenerationIsHonoured.
//
// The registry is consulted again at hydration because the answer can change
// while the model is thinking. This drives that through the real pipeline: the
// author is visible to the prefilter and opted out by the time the quotes are
// bound.
func TestAnOptOutArrivingMidGenerationIsHonoured(t *testing.T) {
	s := newFakeStore(t)
	deps, _ := pipelineDeps(s)

	var late string
	deps.Selector = &lateOptOut{inner: NewFixtureSelector(llmDir), onSelect: func(req Request, sel Selection) {
		late = req.Sent[sel.Wall[0].ID].AuthorKey
		s.optedOut[late] = true
	}}

	if _, err := GenerateRecap(t.Context(), deps, 1); err != nil {
		t.Fatalf("generating: %v", err)
	}
	for _, q := range s.saved {
		if q.AuthorKey == late {
			t.Fatalf("%q opted out during generation and is on the page anyway", late)
		}
	}
}

type lateOptOut struct {
	inner    Selector
	onSelect func(Request, Selection)
}

func (l *lateOptOut) Select(ctx context.Context, req Request) (Selection, Usage, error) {
	sel, u, err := l.inner.Select(ctx, req)
	if err == nil {
		l.onSelect(req, sel)
	}
	return sel, u, err
}

// TestStatsCarryNoModelProse checks the one thing that leaves this package as
// free text: the stats blob.
func TestStatsCarryNoModelProse(t *testing.T) {
	s := newFakeStore(t)
	deps, _ := pipelineDeps(s)
	if _, err := GenerateRecap(t.Context(), deps, 1); err != nil {
		t.Fatal(err)
	}

	var stats map[string]any
	if err := json.Unmarshal(s.savedRecap.Stats, &stats); err != nil {
		t.Fatalf("stats do not parse: %v", err)
	}
	for _, banned := range []string{"excluded", "why", "reason", "verdict", "rejections", "filtered"} {
		if _, present := stats[banned]; present {
			t.Errorf("stats carry %q; the model's reasoning is operator-facing and never reaches the page", banned)
		}
	}
	// Bmiss capture cannot prove a send time, so the page must not claim a
	// peak or a turn for this session.
	if stats["peak"] != nil || stats["turn"] != nil {
		t.Error("a session with approximate timing claimed a peak or a turn")
	}
	if n, _ := stats["unique_chatters"].(float64); n == 0 {
		t.Error("stats report no chatters")
	}
}

// TestExclusionReasonsCannotReachTheStreamer walks the web view model looking
// for anywhere the model's exclusion list could surface.
//
// It lives in this package rather than in internal/web because this is where
// the exclusion reasons are produced, and the guarantee being tested is that
// they stop here. PROJECT.md §6.3 is explicit: the streamer never sees a "here
// is what we filtered" section, not even as a count. That would defeat the
// entire purpose of the page.
func TestExclusionReasonsCannotReachTheStreamer(t *testing.T) {
	banned := []string{"exclu", "reject", "filter", "verdict", "hostile", "why", "reason", "dropped", "removed"}

	var walk func(t reflect.Type, path string, seen map[reflect.Type]bool)
	walk = func(rt reflect.Type, path string, seen map[reflect.Type]bool) {
		for rt.Kind() == reflect.Ptr || rt.Kind() == reflect.Slice || rt.Kind() == reflect.Array {
			rt = rt.Elem()
		}
		if rt.Kind() != reflect.Struct || seen[rt] {
			return
		}
		seen[rt] = true
		for i := 0; i < rt.NumField(); i++ {
			f := rt.Field(i)
			lower := strings.ToLower(f.Name)
			for _, word := range banned {
				if strings.Contains(lower, word) {
					t.Errorf("web.%s has field %s%s.%s, which could carry the model's exclusion reasoning to the streamer",
						rt.Name(), path, rt.Name(), f.Name)
				}
			}
			walk(f.Type, path+rt.Name()+".", seen)
		}
	}
	walk(reflect.TypeOf(web.RecapView{}), "", map[reflect.Type]bool{})
}

// TestNamedSectionsExcludeAuthorsWhoseEveryMessageWasRefused.
//
// The demo corpus carries five crafted backhanded compliments and one ambiguous
// line, all from handles with no history — so all six are first-time speakers,
// all six sort early alphabetically, and all six used to fill "new voices"
// exactly, crowding out the two people who actually said something. A warm
// heading over the handles of the people who sent the insults is the opposite
// of what this page is for.
func TestNamedSectionsExcludeAuthorsWhoseEveryMessageWasRefused(t *testing.T) {
	s := newFakeStore(t)
	deps, _ := pipelineDeps(s)
	if _, err := GenerateRecap(t.Context(), deps, 1); err != nil {
		t.Fatal(err)
	}

	var stats struct {
		CameBack  []statPerson `json:"came_back"`
		NewVoices []statPerson `json:"new_voices"`
		Streaks   []statStreak `json:"streaks"`
	}
	if err := json.Unmarshal(s.savedRecap.Stats, &stats); err != nil {
		t.Fatal(err)
	}

	named := map[string]bool{}
	for _, p := range stats.CameBack {
		named[p.AuthorKey] = true
	}
	for _, p := range stats.NewVoices {
		named[p.AuthorKey] = true
	}
	for _, p := range stats.Streaks {
		named[p.AuthorKey] = true
	}
	if len(named) == 0 {
		t.Fatal("nobody was named; this test would pass vacuously")
	}

	for _, key := range []string{"driveby_1", "driveby_2", "driveby_3", "driveby_4", "driveby_5", "edge_1"} {
		if named[key] {
			t.Errorf("%q sent nothing that survived and is named on the page anyway", key)
		}
	}
	if len(stats.NewVoices) == 0 {
		t.Error("new voices is empty; the genuine first-timers were dropped along with the drive-bys")
	}
}

// TestNamedSectionsKeepTheStrongestClaims.
//
// Six places, and which six was decided by the alphabet: a twenty-one-stream
// streak was dropped in favour of a three-stream one, on a page whose own
// attribution line beside a quote said "21 streams in a row". Ordering by the
// claim with the author key as the tiebreak is exactly as reproducible.
func TestNamedSectionsKeepTheStrongestClaims(t *testing.T) {
	sigs := map[string]Signals{}
	nameable := map[string]bool{}
	handles := map[string]string{}
	// Named so that alphabetical order is the exact reverse of streak length.
	for i := range 9 {
		key := string(rune('a'+i)) + "_viewer"
		sigs[key] = DeriveSignals(HandleHistory{Handle: key, Sessions: attendedRun(40, 9-i)},
			TargetSession{Ordinal: 40, Date: time.Date(2026, 9, 8, 0, 0, 0, 0, time.UTC)}, 3)
		nameable[key] = true
		handles[key] = key
	}

	raw, err := buildStats(statsInput{
		Signals: sigs, Handles: handles, Nameable: nameable, Tier: TierMature,
	})
	if err != nil {
		t.Fatal(err)
	}
	var stats struct {
		Streaks []statStreak `json:"streaks"`
	}
	if err := json.Unmarshal(raw, &stats); err != nil {
		t.Fatal(err)
	}
	if len(stats.Streaks) != maxNamedPeople {
		t.Fatalf("named %d people, want the cap of %d", len(stats.Streaks), maxNamedPeople)
	}
	for i := 1; i < len(stats.Streaks); i++ {
		if stats.Streaks[i].Attended > stats.Streaks[i-1].Attended {
			t.Errorf("%q (%d streams) is listed above %q (%d streams)",
				stats.Streaks[i-1].Handle, stats.Streaks[i-1].Attended,
				stats.Streaks[i].Handle, stats.Streaks[i].Attended)
		}
	}
	if got := stats.Streaks[0].Attended; got != 10 {
		t.Errorf("the longest streak named is %d; the strongest claim was cut", got)
	}
}

// attendedRun is n consecutive sessions ending just before targetOrdinal.
func attendedRun(targetOrdinal, n int) []Attendance {
	base := time.Date(2025, 12, 7, 19, 0, 0, 0, time.UTC)
	var out []Attendance
	for i := targetOrdinal - n; i < targetOrdinal; i++ {
		out = append(out, Attendance{SessionOrdinal: i, Date: base.AddDate(0, 0, 7*i), MessageCount: 3})
	}
	return out
}

// TestPresenceStatsCountTheRoomNotTheCandidateSet.
//
// "N people in chat" is a claim about the room. Counting it from the candidate
// set, which is thresholded so the model has less to read, under-reports it by
// roughly 40% at the deployment default -- and takes the numerator of "X of Y
// back from last stream" from a different population than its denominator.
func TestPresenceStatsCountTheRoomNotTheCandidateSet(t *testing.T) {
	target := TargetSession{Ordinal: 40, Date: time.Date(2026, 9, 8, 0, 0, 0, 0, time.UTC)}

	// Eighteen people were in the room; the candidate set has the eleven who
	// said more than one thing.
	var attendance []store.AuthorSession
	sigs := map[string]Signals{}
	lastStream := map[string]bool{}
	for i := range 18 {
		key := fmt.Sprintf("viewer_%02d", i)
		attendance = append(attendance, store.AuthorSession{
			AuthorKey: key, DisplayHandle: key, SessionOrdinal: 40, SessionDate: target.Date,
			MessageCount: 1,
		})
		if i < 11 {
			sigs[key] = DeriveSignals(HandleHistory{Handle: key}, target, 4)
		}
		// Half of the room was here last time, including people the candidate
		// floor removed.
		if i%2 == 0 {
			lastStream[key] = true
		}
	}

	raw, err := buildStats(statsInput{
		Signals: sigs, Attendance: attendance, LastStream: lastStream,
		Nameable: map[string]bool{}, Tier: TierMature,
	})
	if err != nil {
		t.Fatal(err)
	}
	var stats struct {
		UniqueChatters     int `json:"unique_chatters"`
		ReturningChatters  int `json:"returning_chatters"`
		LastStreamChatters int `json:"last_stream_chatters"`
	}
	if err := json.Unmarshal(raw, &stats); err != nil {
		t.Fatal(err)
	}
	if stats.UniqueChatters != 18 {
		t.Errorf("the page says %d people were in chat; 18 handles spoke", stats.UniqueChatters)
	}
	// Numerator and denominator must come from the same population, or the
	// ratio is comparing two different sets of people.
	if stats.ReturningChatters != 9 || stats.LastStreamChatters != 9 {
		t.Errorf("returning stat is %d of %d, want 9 of 9",
			stats.ReturningChatters, stats.LastStreamChatters)
	}
}

// TestFixtureMissIsLoud is the reason the recorded responses are keyed by the
// candidate-set hash at all. Change the prefilter and this fails; it must never
// silently fall back to a stale answer.
func TestFixtureMissIsLoud(t *testing.T) {
	fx := loadLLMFixture(t)
	stale := fx.Request
	stale.CandidateSetSHA[0] ^= 0xff

	if _, _, err := NewFixtureSelector(llmDir).Select(t.Context(), stale); !errors.Is(err, ErrFixtureMiss) {
		t.Fatalf("err = %v, want ErrFixtureMiss", err)
	}
	review, err := BuildReviewRequest(SelectionModel, SelectionMaxTokens, fx.Request, []string{fx.Request.Order[0]})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := NewFixtureHostileReader(hostileDir).Review(t.Context(), review); !errors.Is(err, ErrFixtureMiss) {
		t.Fatalf("reviewing an unrecorded message: err = %v, want ErrFixtureMiss", err)
	}
}

// TestDepsMustBeComplete: a missing dependency is a programming error, caught
// before any cost is incurred rather than as a nil dereference halfway through.
func TestDepsMustBeComplete(t *testing.T) {
	s := newFakeStore(t)
	good, _ := pipelineDeps(s)

	for name, break_ := range map[string]func(*Deps){
		"no store":    func(d *Deps) { d.Store = nil },
		"no selector": func(d *Deps) { d.Selector = nil },
		"no reviewer": func(d *Deps) { d.Hostile = nil },
		"no clock":    func(d *Deps) { d.Now = nil },
		"no model":    func(d *Deps) { d.Model = "" },
		"no cap":      func(d *Deps) { d.Limits.MaxRecapsPerDay = 0 },
		"bad config":  func(d *Deps) { d.Config.TokenBudget = 0 },
	} {
		t.Run(name, func(t *testing.T) {
			deps := good
			break_(&deps)
			if _, err := GenerateRecap(t.Context(), deps, 1); err == nil {
				t.Fatal("generated a recap with an incomplete Deps")
			}
		})
	}
}

// TestDefaultLimitsMatchTheDocumentedCaps.
//
// The two numbers are the MVP caps in CLAUDE.md, and they are the whole of
// "cost cap enforced in code, not in discipline". A change here is a change to
// what a bad week costs.
func TestDefaultLimitsMatchTheDocumentedCaps(t *testing.T) {
	l := DefaultLimits()
	if l.MaxWatchedChannels != 50 {
		t.Errorf("watched-channel cap is %d, CLAUDE.md says 50", l.MaxWatchedChannels)
	}
	if l.MaxRecapsPerDay != 50 {
		t.Errorf("daily recap budget is %d, CLAUDE.md says at most 50", l.MaxRecapsPerDay)
	}
	if l.MinAuthorMessages < 1 {
		t.Errorf("min_author_messages is %d", l.MinAuthorMessages)
	}
}

// TestRatePerMinuteCountsTheMinuteAroundTheAnchor.
//
// The peak and the turn only render for a session whose timing is exact, which
// Bmiss capture never is today, so this is the one part of the stats that the
// end-to-end fixture cannot reach. It is the Twitch and YouTube path, and it is
// tested directly rather than left uncovered.
func TestRatePerMinuteCountsTheMinuteAroundTheAnchor(t *testing.T) {
	at := time.Date(2026, 9, 6, 21, 0, 0, 0, time.UTC)
	var msgs []store.Message
	for _, offset := range []time.Duration{-90 * time.Second, -29 * time.Second, 0, 20 * time.Second, 29 * time.Second, 45 * time.Second} {
		m := store.Message{}
		m.SentAt = at.Add(offset)
		msgs = append(msgs, m)
	}
	if got := ratePerMinute(msgs, at); got != 4 {
		t.Fatalf("got %d messages in the minute around the anchor, want 4", got)
	}
	if got := ratePerMinute(nil, at); got != 0 {
		t.Fatalf("got %d for an empty session", got)
	}
}

// TestNamedViewersAreNamedAsTheyAppeared.
//
// Signals are keyed by the folded author key; the page shows the handle as it
// was displayed. Being named in "who came back" is being published just as much
// as being quoted, so the name has to be the real one and the author key has to
// travel with it for the opt-out registry to reach the section at all.
func TestNamedViewersAreNamedAsTheyAppeared(t *testing.T) {
	s := newFakeStore(t)
	deps, _ := pipelineDeps(s)
	if _, err := GenerateRecap(t.Context(), deps, 1); err != nil {
		t.Fatal(err)
	}

	displayed := map[string]string{}
	for _, m := range s.fx.Messages {
		displayed[m.AuthorKey] = m.AuthorHandle
	}

	var stats struct {
		CameBack  []statPerson `json:"came_back"`
		NewVoices []statPerson `json:"new_voices"`
		Streaks   []statStreak `json:"streaks"`
	}
	if err := json.Unmarshal(s.savedRecap.Stats, &stats); err != nil {
		t.Fatal(err)
	}
	named := 0
	check := func(handle, key string) {
		named++
		if key == "" {
			t.Errorf("%q is named with no author key; the opt-out registry cannot reach it", handle)
		}
		if want := displayed[key]; want != "" && handle != want {
			t.Errorf("named %q, but the handle as displayed is %q", handle, want)
		}
	}
	for _, p := range stats.CameBack {
		check(p.Handle, p.AuthorKey)
	}
	for _, p := range stats.NewVoices {
		check(p.Handle, p.AuthorKey)
	}
	for _, p := range stats.Streaks {
		check(p.Handle, p.AuthorKey)
	}
	if named == 0 {
		t.Fatal("the fixture named nobody; this test is passing vacuously")
	}
}
