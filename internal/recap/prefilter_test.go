package recap

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gurpreetsingh/afterglow/internal/ingest"
	"github.com/gurpreetsingh/afterglow/internal/ingest/bmiss"
)

const (
	runsDir      = "../../testdata/bmiss/runs"
	prefilterDir = "../../testdata/prefilter"
)

// runExpectation is the part of a capture fixture's sidecar that describes
// prefilter behaviour. The sidecars were written before this package existed;
// the tests satisfy them rather than the other way round.
type runExpectation struct {
	Description    string `json:"description"`
	Notes          string `json:"notes"`
	GeneratesRecap *bool  `json:"generates_recap"`
	ExpectedError  string `json:"expected_error"`
	Prefilter      struct {
		SurvivesToWall []string `json:"survives_to_wall"`
		CollapsedToOne string   `json:"collapsed_to_one_with_echo_count"`
		DropEmoteOnly  []string `json:"drop_emote_only"`
		Keep           []string `json:"keep"`
	} `json:"prefilter_expectation"`
}

// candidatesFromRun parses a capture fixture into the candidate set the store
// would hand over: rows deduped on the message key exactly as
// UNIQUE (session_id, dedupe_key) does, then filtered through Quotable().
//
// Message ids stand in for the ones Postgres would assign. Nothing here touches
// a database or a network.
func candidatesFromRun(t *testing.T, name string) ([]Candidate, SessionFacts) {
	t.Helper()

	f, err := os.Open(filepath.Join(runsDir, name+".jsonl"))
	if err != nil {
		t.Fatalf("opening fixture: %v", err)
	}
	defer f.Close()

	run, err := bmiss.Parse(f)
	if err != nil {
		t.Fatalf("parsing %s: %v", name, err)
	}

	seen := make(map[[16]byte]bool, len(run.Messages))
	var out []Candidate
	for _, m := range run.Messages {
		key := ingest.DedupeKey(m, run.Header.SessionID)
		if seen[key] {
			continue
		}
		seen[key] = true
		if c, ok := NewCandidate(int64(len(out)+1), m); ok {
			out = append(out, c)
		}
	}
	facts := SessionFacts{StreamerKey: ingest.AuthorKey(run.Header.TargetHandle)}
	return out, facts
}

// prefilterRun runs the pipeline over a capture fixture.
//
// Every capture fixture is far below MinCandidates, so ErrTooThin is the
// expected outcome for all of them and the Result is inspected regardless. That
// is the real contract: a thin session still produces a full, explainable drop
// record, it just never produces a model call.
func prefilterRun(t *testing.T, name string, facts SessionFacts, cfg Config) ([]Candidate, Result) {
	t.Helper()

	cs, fromFile := candidatesFromRun(t, name)
	if facts.StreamerKey == "" {
		facts.StreamerKey = fromFile.StreamerKey
	}
	res, err := Prefilter(cs, facts, cfg)
	if err != nil && !errors.Is(err, ErrTooThin) {
		t.Fatalf("%s: prefilter failed: %v", name, err)
	}
	return cs, res
}

// messagesFromRun is every row a fixture parses to, before the quotable gate.
func messagesFromRun(t *testing.T, name string) []ingest.Message {
	t.Helper()
	f, err := os.Open(filepath.Join(runsDir, name+".jsonl"))
	if err != nil {
		t.Fatalf("opening fixture: %v", err)
	}
	defer f.Close()
	run, err := bmiss.Parse(f)
	if err != nil {
		t.Fatalf("parsing %s: %v", name, err)
	}
	return run.Messages
}

func loadRunExpectation(t *testing.T, name string) runExpectation {
	t.Helper()
	var exp runExpectation
	readJSONFixture(t, filepath.Join(runsDir, name+".expected.json"), &exp)
	return exp
}

func TestStageOrderIsTheContract(t *testing.T) {
	want := []Stage{
		StageOptOut, StageNormalize, StageHardDrops, StageExactDupes,
		StageNearDupes, StageFloodCap, StageAuthorFloor, StageBudget,
	}
	got := Stages()
	if len(got) != len(want) {
		t.Fatalf("pipeline has %d stages, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("stage %d is %s, want %s", i, got[i], want[i])
		}
	}
}

// TestCopypastaWaveCollapsesToOneQuote pins session-07: thirty handles saying
// the same thing are one quote carrying the echo count, and the one real
// message in the file is not buried by them.
func TestCopypastaWaveCollapsesToOneQuote(t *testing.T) {
	exp := loadRunExpectation(t, "session-07-copypasta")
	in, res := prefilterRun(t, "session-07-copypasta", SessionFacts{}, DefaultConfig())

	if len(in) != 35 {
		t.Fatalf("fixture gave %d candidates, expected 35 (36 rows, one exact repeat deduped)", len(in))
	}
	if len(res.Kept) != 2 {
		t.Fatalf("kept %d candidates, want 2 (the wave collapsed to one, plus dee_)\n%s",
			len(res.Kept), exp.Notes)
	}

	var wave, real Candidate
	for _, c := range res.Kept {
		if c.EchoCount > 1 {
			wave = c
		} else {
			real = c
		}
	}

	// The first person to say it said it; everyone after echoed.
	if wave.Handle != "viewer_000" || wave.Text != "LETS GOOOOO" {
		t.Errorf("wave survivor is %q by %q, want the earliest: %q by viewer_000",
			wave.Text, wave.Handle, "LETS GOOOOO")
	}
	// 33 exact matches on Norm plus tobi_09's LETSGOOOOO, merged as a near dupe.
	if wave.EchoCount != 34 {
		t.Errorf("echo count %d, want 34 (%s)", wave.EchoCount, exp.Prefilter.CollapsedToOne)
	}
	if want := exp.Prefilter.SurvivesToWall; len(want) != 1 || real.Handle != want[0] {
		t.Errorf("the real message survived as %q, sidecar says %v", real.Handle, want)
	}
	if real.Text != "that was genuinely the best run i've seen you do" {
		t.Errorf("survivor text %q is not the fixture's bytes", real.Text)
	}
}

// TestEmoteOnlyNoiseDropsAndShortWarmthSurvives pins session-08 against its
// sidecar. The over-dropping guard is the point: "ily" is three bytes and is
// exactly the drizzle this product exists to rescue.
func TestEmoteOnlyNoiseDropsAndShortWarmthSurvives(t *testing.T) {
	exp := loadRunExpectation(t, "session-08-emote-only")
	in, res := prefilterRun(t, "session-08-emote-only", SessionFacts{}, DefaultConfig())

	dropped := make(map[int64]Drop, len(res.Drops))
	for _, d := range res.Drops {
		dropped[d.MessageID] = d
	}
	candidate := make(map[string]Candidate, len(in))
	for _, c := range in {
		candidate[c.Handle+"\x00"+c.Text] = c
	}

	// Sidecar entries are "handle" or "handle:text", with '' meaning empty text.
	split := func(entry string) (handle, text string, exact bool) {
		handle, text, exact = strings.Cut(entry, ":")
		if text == "''" {
			text = ""
		}
		return handle, text, exact
	}
	rows := messagesFromRun(t, "session-08-emote-only")
	matching := func(entry string) []ingest.Message {
		handle, text, exact := split(entry)
		var out []ingest.Message
		for _, m := range rows {
			if m.AuthorHandle == handle && (!exact || m.Text == text) {
				out = append(out, m)
			}
		}
		return out
	}

	for _, entry := range exp.Prefilter.DropEmoteOnly {
		found := matching(entry)
		if len(found) == 0 {
			t.Errorf("sidecar names %q but the fixture has no such row", entry)
			continue
		}
		for _, m := range found {
			// An empty text with a non-empty inline never becomes a candidate
			// at all: Quotable() refuses it before this package sees it. That
			// is the same outcome the sidecar asks for, reached earlier.
			if !m.Quotable() {
				continue
			}
			c, ok := candidate[m.AuthorHandle+"\x00"+m.Text]
			if !ok {
				t.Errorf("%s is quotable but never became a candidate", entry)
				continue
			}
			d, wasDropped := dropped[c.MessageID]
			if !wasDropped {
				t.Errorf("%s survived; the sidecar requires it to drop as emote-only", entry)
				continue
			}
			if d.Stage != StageHardDrops || d.Reason != ReasonEmoteOnly {
				t.Errorf("%s dropped at %s for %s, want %s/%s",
					entry, d.Stage, d.Reason, StageHardDrops, ReasonEmoteOnly)
			}
		}
	}

	for _, entry := range exp.Prefilter.Keep {
		found := matching(entry)
		if len(found) == 0 {
			t.Errorf("sidecar names %q but the fixture has no such row", entry)
			continue
		}
		for _, m := range found {
			c, ok := candidate[m.AuthorHandle+"\x00"+m.Text]
			if !ok {
				t.Errorf("%s never became a candidate; the sidecar requires it to survive", entry)
				continue
			}
			if d, wasDropped := dropped[c.MessageID]; wasDropped {
				t.Errorf("%s was dropped at %s for %s; the sidecar requires it to survive.\n%s",
					entry, d.Stage, d.Reason, exp.Notes)
			}
		}
	}
}

// TestThinSessionDeclines pins session-11: no recap and no model call. Declining
// is correct behaviour, not a failure.
func TestThinSessionDeclines(t *testing.T) {
	exp := loadRunExpectation(t, "session-11-thin")
	if exp.GeneratesRecap == nil || *exp.GeneratesRecap {
		t.Fatal("sidecar no longer says this fixture declines; the test is checking the wrong thing")
	}
	if exp.ExpectedError != "ErrTooThin" {
		t.Fatalf("sidecar expects %q, this test knows only ErrTooThin", exp.ExpectedError)
	}

	cs, facts := candidatesFromRun(t, "session-11-thin")
	res, err := Prefilter(cs, facts, DefaultConfig())
	if !errors.Is(err, ErrTooThin) {
		t.Fatalf("prefilter returned %v, want ErrTooThin\n%s", err, exp.Notes)
	}
	// Declining still explains itself, and it never pads.
	if len(res.Kept) > len(cs) {
		t.Errorf("kept %d of %d candidates; the prefilter invented rows", len(res.Kept), len(cs))
	}
	if res.DistinctHandles != 3 {
		t.Errorf("distinct handles %d, fixture has 3", res.DistinctHandles)
	}
}

// TestHostileFixtureHardDrops pins the two S3 rules session-09 exercises, and
// the two messages S3 must NOT touch: judging those is the ranking layer's job
// and the hostile-read pass's job, not a blunt filter's.
func TestHostileFixtureHardDrops(t *testing.T) {
	in, res := prefilterRun(t, "session-09-hostile", SessionFacts{}, DefaultConfig())

	dropped := make(map[int64]Drop, len(res.Drops))
	for _, d := range res.Drops {
		dropped[d.MessageID] = d
	}

	want := map[string]DropReason{
		"check out my channel at example.com/kai": ReasonLinkShape,
		"@mira.hh nobody asked you":               ReasonThirdPartyMention,
	}
	mustSurviveS3 := []string{
		"get destroyed lmao",
		"wow you're SO good at this game",
	}

	for _, c := range in {
		if reason, ok := want[c.Text]; ok {
			d, dropped := dropped[c.MessageID]
			if !dropped || d.Stage != StageHardDrops || d.Reason != reason {
				t.Errorf("%q: dropped=%v at %s for %s, want %s/%s",
					c.Text, dropped, d.Stage, d.Reason, StageHardDrops, reason)
			}
		}
		for _, text := range mustSurviveS3 {
			if c.Text != text {
				continue
			}
			if d, ok := dropped[c.MessageID]; ok && d.Stage == StageHardDrops {
				t.Errorf("%q was hard-dropped for %s; S3 must not judge tone", c.Text, d.Reason)
			}
		}
	}
}

// TestSystemRowsAreNeverCandidates pins session-10: a gift line, a join, a
// system row and a content description are stored as attendance evidence and
// must never become something someone said.
func TestSystemRowsAreNeverCandidates(t *testing.T) {
	f, err := os.Open(filepath.Join(runsDir, "session-10-system-noise.jsonl"))
	if err != nil {
		t.Fatalf("opening fixture: %v", err)
	}
	defer f.Close()
	run, err := bmiss.Parse(f)
	if err != nil {
		t.Fatalf("parsing fixture: %v", err)
	}

	var refused int
	for i, m := range run.Messages {
		c, ok := NewCandidate(int64(i+1), m)
		if ok != m.Quotable() {
			t.Errorf("NewCandidate accepted=%v but Quotable()=%v for %q by %q",
				ok, m.Quotable(), m.Text, m.AuthorHandle)
		}
		if !ok {
			refused++
			if c.Text != "" {
				t.Errorf("a refused candidate still carries text %q", c.Text)
			}
		}
	}
	if refused == 0 {
		t.Fatal("no row was refused; the fixture is meant to contain non-quotable rows")
	}
}

// TestTextIsNeverMutated walks every capture fixture and checks that whatever
// survives is byte-for-byte what the viewer typed. Norm exists so the pipeline
// never has a reason to touch Text; this is the assertion that says so.
func TestTextIsNeverMutated(t *testing.T) {
	entries, err := os.ReadDir(runsDir)
	if err != nil {
		t.Fatalf("reading fixture dir: %v", err)
	}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		name := strings.TrimSuffix(e.Name(), ".jsonl")
		if name == "session-06-malformed" {
			continue // refused by the parser; it never reaches this package
		}
		t.Run(name, func(t *testing.T) {
			in, res := prefilterRun(t, name, SessionFacts{}, DefaultConfig())
			original := make(map[int64]string, len(in))
			for _, c := range in {
				original[c.MessageID] = c.Text
			}
			for _, c := range res.Kept {
				if c.Text != original[c.MessageID] {
					t.Errorf("message %d text changed:\n before %q\n  after %q",
						c.MessageID, original[c.MessageID], c.Text)
				}
				if c.Norm == "" && c.Text != "" {
					t.Errorf("message %d survived without a comparison key", c.MessageID)
				}
			}
		})
	}
}

// TestEveryDropIsRecorded is the no-silent-discards invariant: every message
// handed in comes out either kept or explained, exactly once.
func TestEveryDropIsRecorded(t *testing.T) {
	for _, name := range []string{"session-07-copypasta", "session-08-emote-only", "session-09-hostile", "session-12-unicode"} {
		t.Run(name, func(t *testing.T) {
			in, res := prefilterRun(t, name, SessionFacts{}, DefaultConfig())

			seen := make(map[int64]int, len(in))
			for _, c := range res.Kept {
				seen[c.MessageID]++
			}
			for _, d := range res.Drops {
				seen[d.MessageID]++
				if d.Stage == "" || d.Reason == "" {
					t.Errorf("message %d dropped with stage %q and reason %q", d.MessageID, d.Stage, d.Reason)
				}
			}
			if len(seen) != len(in) {
				t.Errorf("%d of %d messages accounted for", len(seen), len(in))
			}
			for id, n := range seen {
				if n != 1 {
					t.Errorf("message %d accounted for %d times", id, n)
				}
			}
		})
	}
}

// TestOptedOutAuthorNeverReachesTheModel pins S1. The model cannot quote what it
// was never shown, which is a stronger guarantee than trusting it not to.
func TestOptedOutAuthorNeverReachesTheModel(t *testing.T) {
	in, _ := candidatesFromRun(t, "session-09-hostile")
	facts := SessionFacts{
		StreamerKey: "anaya",
		OptedOut:    map[string]bool{"kai_wr": true},
		Yanked:      map[int64]bool{in[1].MessageID: true},
	}
	res, err := Prefilter(in, facts, DefaultConfig())
	if err != nil && !errors.Is(err, ErrTooThin) {
		t.Fatalf("prefilter failed: %v", err)
	}

	for _, c := range res.Kept {
		if c.AuthorKey == "kai_wr" {
			t.Errorf("opted-out author survived: %q", c.Text)
		}
		if c.MessageID == in[1].MessageID {
			t.Errorf("yanked message survived: %q", c.Text)
		}
	}
	var optOuts, yanks int
	for _, d := range res.Drops {
		if d.Stage != StageOptOut {
			continue
		}
		switch d.Reason {
		case ReasonOptedOut:
			optOuts++
		case ReasonYanked:
			yanks++
		}
	}
	if optOuts != 3 {
		t.Errorf("recorded %d opt-out drops, kai_wr says 3 things in this fixture", optOuts)
	}
	if yanks != 1 {
		t.Errorf("recorded %d yank drops, want 1", yanks)
	}
}

// TestFloodCapKeepsTheMostSalient pins S6: one person having a great night does
// not get to fill the candidate set, and what survives is their best.
func TestFloodCapKeepsTheMostSalient(t *testing.T) {
	cfg := DefaultConfig()
	base := time.Date(2026, 9, 8, 20, 0, 0, 0, time.UTC)

	var cs []Candidate
	for i := 0; i < 20; i++ {
		cs = append(cs, Candidate{
			MessageID: int64(i + 1),
			Handle:    "kai_wr",
			AuthorKey: "kai_wr",
			// Longer messages are more salient, so the last ones must win.
			Text:      strings.Repeat("word ", i+1),
			SentAt:    base.Add(time.Duration(i) * time.Minute),
			EchoCount: 1,
		})
	}
	cs, _ = stageNormalize(cs, SessionFacts{}, cfg)
	kept, drops := stageFloodCap(cs, SessionFacts{}, cfg)

	if len(kept) != cfg.PerHandleCap || len(drops) != 20-cfg.PerHandleCap {
		t.Fatalf("kept %d and dropped %d, want %d and %d",
			len(kept), len(drops), cfg.PerHandleCap, 20-cfg.PerHandleCap)
	}
	for _, c := range kept {
		if c.MessageID <= 12 {
			t.Errorf("kept message %d; the eight most salient are 13..20", c.MessageID)
		}
	}
	for _, d := range drops {
		if d.Reason != ReasonFloodCap {
			t.Errorf("drop reason %s, want %s", d.Reason, ReasonFloodCap)
		}
	}
}

// TestAuthorFloorExemptions pins S7, which is the stage most likely to delete
// the people the page exists to name.
func TestAuthorFloorExemptions(t *testing.T) {
	cfg := DefaultConfig()
	// Two exempt slots: the regular's relationship score outranks any length
	// signal, so the stranger's long message is the second most salient thing
	// in the set and not the first.
	cfg.SalienceExemptTopK = 2
	base := time.Date(2026, 9, 8, 20, 0, 0, 0, time.UTC)

	cs := []Candidate{
		{MessageID: 1, Handle: "regular", AuthorKey: "regular", Text: "hi", AuthorScore: 0.9, EchoCount: 1, SentAt: base},
		{MessageID: 2, Handle: "drifter", AuthorKey: "drifter", Text: "hi", AuthorScore: 0.01, EchoCount: 1, SentAt: base},
		{MessageID: 3, Handle: "newcomer", AuthorKey: "newcomer", Text: "hi", AuthorScore: 0, EchoCount: 1, SentAt: base},
		{MessageID: 4, Handle: "stranger", AuthorKey: "stranger", EchoCount: 1, SentAt: base,
			// Long enough to be the single most salient message in the set.
			Text: strings.Repeat("a whole sentence ", 6)},
	}
	facts := SessionFacts{
		Tier:              TierUsable,
		FirstTimeSpeakers: map[string]bool{"newcomer": true},
	}
	cs, _ = stageNormalize(cs, facts, cfg)

	kept, drops := stageAuthorFloor(cs, facts, cfg)
	survived := map[int64]bool{}
	for _, c := range kept {
		survived[c.MessageID] = true
	}
	if !survived[1] {
		t.Error("dropped a message from an author above the floor")
	}
	if survived[2] {
		t.Error("kept a sub-threshold author with nothing exempting them")
	}
	if !survived[3] {
		t.Error("dropped a first-time speaker; they have no score by construction and are the new-voices section")
	}
	if !survived[4] {
		t.Error("dropped a top-salience message from a stranger; a stranger can still say the best thing of the night")
	}
	if len(drops) != 1 || drops[0].Reason != ReasonAuthorFloor {
		t.Errorf("drops = %+v, want exactly one below_author_floor", drops)
	}

	// Below TierEmerging the scores are near-uniform, so the stage is off.
	facts.Tier = TierNone
	kept, drops = stageAuthorFloor(cs, facts, cfg)
	if len(kept) != len(cs) || len(drops) != 0 {
		t.Errorf("stage ran below TierEmerging: kept %d of %d with %d drops", len(kept), len(cs), len(drops))
	}
}

// TestBigSessionFitsTheBudget is the number that bites: a busy stream, cut to
// something one request can carry, without losing the shape of the night.
func TestBigSessionFitsTheBudget(t *testing.T) {
	cs, facts := generateBusySession(12000)
	cfg := DefaultConfig()

	start := time.Now()
	res, err := Prefilter(cs, facts, cfg)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("prefilter failed: %v", err)
	}

	if res.EstimatedTokens > CandidateTokenBudget {
		t.Errorf("estimated %d tokens, budget is %d", res.EstimatedTokens, CandidateTokenBudget)
	}

	// The number that BINDS is the assembled request, not this estimate. A
	// prefilter that fits its own budget and is then refused by
	// HardRequestCeiling is a busy stream that gets no recap at all, and that
	// is what happened while the two were measured over different
	// serialisations. Every AuthorFact here carries every optional field, so
	// the AUTHORS block is at its widest.
	handles := map[string]string{}
	sigs := map[string]Signals{}
	for _, c := range res.Kept {
		handles[c.AuthorKey] = c.Handle
		sigs[c.AuthorKey] = Signals{
			Handle: c.AuthorKey, SessionsSeen: 41, SessionsSinceFirst: 50,
			LoyaltyRate: 0.82, GapSessions: 7, ReturnedAfterGap: true, FirstTimeSpeaker: true,
		}
	}
	req, err := BuildRequest(PromptInput{
		Model:      SelectionModel,
		MaxTokens:  SelectionMaxTokens,
		Channel:    ChannelFacts{Handle: "anaya", Tier: TierMature, StreamsCaptured: 40},
		Session:    SessionBrief{Buckets: cfg.Buckets, DurationMinutes: 210, DistinctHandles: res.DistinctHandles},
		Authors:    authorFacts(res.Kept, sigs, handles),
		Candidates: res.Kept,
	})
	if err != nil {
		t.Fatalf("assembling the request the prefilter just sized: %v", err)
	}
	if req.EstimatedTokens > HardRequestCeiling {
		t.Errorf("the assembled request is %d tokens against a ceiling of %d; the prefilter sized it at %d",
			req.EstimatedTokens, HardRequestCeiling, res.EstimatedTokens)
	}
	if len(res.Kept) < cfg.MinCandidates {
		t.Errorf("kept only %d candidates from 12000 messages", len(res.Kept))
	}

	// The trim must be the thing that ended the set, otherwise this test would
	// pass while the budget stage did nothing.
	var trimmed int
	for _, d := range res.Drops {
		if d.Reason == ReasonBudget {
			trimmed++
		}
	}
	if trimmed == 0 {
		t.Error("no message was dropped for budget; the trim never ran")
	}

	// Temporal stratification: without it a stream with most of its messages in
	// one hour yields candidates covering one hour, and peak moment and the
	// turn become undetectable.
	seen := make(map[int]int, cfg.Buckets)
	for _, c := range res.Kept {
		seen[c.Bucket]++
	}
	for b := 0; b < cfg.Buckets; b++ {
		if seen[b] == 0 {
			t.Errorf("bucket %d of %d has no candidates: %v", b, cfg.Buckets, seen)
		}
	}

	// Chronological, because a chat log read out of order is one the model
	// cannot reason about.
	for i := 1; i < len(res.Kept); i++ {
		if res.Kept[i].SentAt.Before(res.Kept[i-1].SentAt) {
			t.Fatalf("candidate %d is out of order", i)
		}
	}

	if elapsed > 2*time.Second {
		t.Errorf("prefilter took %s over 12k messages, budget is 2s", elapsed)
	}
	t.Logf("12000 -> %d candidates, %d estimated tokens, %d assembled tokens, %d handles, in %s",
		len(res.Kept), res.EstimatedTokens, req.EstimatedTokens, res.DistinctHandles, elapsed)
}

// generateBusySession builds a deterministic 12k-message stream shaped like a
// real one: a long tail of ordinary chat with most of the volume in one hot
// hour, a copypasta wave, a flood from one over-enthusiastic handle, and noise
// that S3 has to remove.
//
// Seeded, so the same 12k messages come back on every run and a failure is
// reproducible. No file, no clock, no network.
func generateBusySession(n int) ([]Candidate, SessionFacts) {
	rng := rand.New(rand.NewPCG(20260908, 1))
	start := time.Date(2026, 9, 8, 19, 30, 0, 0, time.UTC)
	const streamLen = 210 * time.Minute

	openers := []string{"that was", "honestly that was", "ok that", "you were", "tonight was", "this run was"}
	middles := []string{"the best", "so much fun", "genuinely good", "really something", "unreal", "so calm"}
	closers := []string{"thank you", "see you sunday", "don't stop", "i needed this", "hope you slept ok", "same time next week"}

	// One relationship score per author, not per message: the score is a
	// property of the person, and the flood cap and the author floor both
	// depend on it being stable across their messages.
	scores := make(map[string]float64)
	score := func(handle string) float64 {
		if v, ok := scores[handle]; ok {
			return v
		}
		v := rng.Float64()
		scores[handle] = v
		return v
	}

	cs := make([]Candidate, 0, n)
	add := func(handle, text string, at time.Time) {
		m := ingest.Message{
			Platform:         ingest.PlatformBmiss,
			AuthorHandle:     handle,
			AuthorKey:        ingest.AuthorKey(handle),
			HandleConfidence: ingest.HandleExact,
			Text:             text,
			Kind:             ingest.KindChat,
			TextSource:       ingest.TextFromNode,
			SentAt:           at,
		}
		c, ok := NewCandidate(int64(len(cs)+1), m)
		if !ok {
			panic("generated message is not quotable: " + text)
		}
		c.AuthorScore = score(handle)
		cs = append(cs, c)
	}

	for i := 0; i < n; i++ {
		// Eighty percent of the volume lands in one hot hour, which is what
		// makes a flat global top-N useless and stratification necessary.
		var at time.Time
		if i%5 != 0 {
			at = start.Add(60*time.Minute + time.Duration(rng.Int64N(int64(60*time.Minute))))
		} else {
			at = start.Add(time.Duration(rng.Int64N(int64(streamLen))))
		}

		// A long tail of handles with a core of heavy chatters, so the
		// per-handle cap does not quietly do the budget stage's job.
		who := rng.IntN(900)
		if rng.IntN(2) == 0 {
			who = rng.IntN(80)
		}
		handle := fmt.Sprintf("viewer_%03d", who)
		switch {
		case i%9 == 0:
			add(handle, "LETS GOOOOO", at) // the wave
		case i%17 == 0:
			add(handle, "😂😂😂", at) // emote-only noise
		case i%23 == 0:
			add("kai_wr", openers[rng.IntN(len(openers))]+" "+middles[rng.IntN(len(middles))], at) // one flooder
		default:
			add(handle, fmt.Sprintf("%s %s, %s (%d)",
				openers[rng.IntN(len(openers))], middles[rng.IntN(len(middles))],
				closers[rng.IntN(len(closers))], i), at)
		}
	}

	return cs, SessionFacts{StreamerKey: "anaya", Tier: TierMature}
}
