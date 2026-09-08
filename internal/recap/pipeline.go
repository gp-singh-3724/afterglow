// The whole recap, end to end, in the order the money is spent.
//
// Cost caps come FIRST, before a single row is read: the watched-channel cap,
// then the per-day recap budget, both enforced in code rather than in
// discipline. Everything that can decline — a channel nobody is paying for, a
// budget already spent, a session too thin to be worth sending — declines
// BEFORE the model call, because a decline after the call has already cost the
// money it was meant to save.

package recap

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/gurpreetsingh/afterglow/internal/ingest"
	"github.com/gurpreetsingh/afterglow/internal/store"
)

// Store is the slice of the database this pipeline touches.
//
// It is a seam, not a repository abstraction: there is exactly one
// implementation, *store.DB, asserted below, and there will never be a second.
// It exists because the alternative is a pipeline whose only test needs
// Postgres, and a recap generator that cannot be exercised offline is one that
// is never exercised at all.
type Store interface {
	WatchedChannels(ctx context.Context) ([]store.Channel, error)
	BeginRecap(ctx context.Context, sessionID int64, budgetDay time.Time, maxPerDay int) (store.Recap, error)
	SessionOrdinal(ctx context.Context, channelID, sessionID int64) (int, int, error)
	RecapCandidates(ctx context.Context, sessionID int64, minAuthorMessages int) ([]store.Message, error)
	YankedMessageIDs(ctx context.Context, sessionID int64) (map[int64]bool, error)
	AuthorHistory(ctx context.Context, channelID int64, beforeSessionOrdinal int) ([]store.AuthorSession, error)
	SessionAttendance(ctx context.Context, sessionID int64) ([]store.AuthorSession, error)
	IsOptedOut(ctx context.Context, platform, authorKey string, channelID int64) (bool, error)
	MessageByID(ctx context.Context, id int64) (store.Message, error)
	SaveRecap(ctx context.Context, r store.Recap, quotes []store.RecapQuote) error
	FailRecap(ctx context.Context, recapID int64, cause string) error
}

var _ Store = (*store.DB)(nil)

// Limits are the deployment's cost caps. They are properties of the deployment,
// never of a channel, which is why they are not in the per-channel Config.
type Limits struct {
	MaxWatchedChannels int
	MaxRecapsPerDay    int

	// MinAuthorMessages is the SQL-side prefilter: someone who said one thing
	// all night is not yet a candidate set. Counting includes joins and gifts,
	// so a quiet regular who spoke once at the end still qualifies.
	MinAuthorMessages int
}

// DefaultLimits matches the MVP numbers in CLAUDE.md: 50 watched channels, at
// most 50 recaps a day.
func DefaultLimits() Limits {
	return Limits{MaxWatchedChannels: 50, MaxRecapsPerDay: 50, MinAuthorMessages: 2}
}

// Deps is everything GenerateRecap needs from outside itself.
type Deps struct {
	Store    Store
	Selector Selector
	Hostile  HostileReader

	// Now is injected so a regenerated recap is reproducible and a test does
	// not depend on the wall clock.
	Now func() time.Time

	Limits  Limits
	Weights Weights
	Config  Config
	Model   string
}

func (d Deps) validate() error {
	switch {
	case d.Store == nil:
		return errors.New("recap: no store")
	case d.Selector == nil:
		return errors.New("recap: no selector")
	case d.Hostile == nil:
		return errors.New("recap: no hostile reader")
	case d.Now == nil:
		return errors.New("recap: no clock")
	case d.Limits.MaxWatchedChannels <= 0 || d.Limits.MaxRecapsPerDay <= 0:
		return errors.New("recap: cost caps must be positive")
	case d.Model == "":
		return errors.New("recap: no model")
	}
	return d.Config.Validate()
}

// GenerateRecap produces one session's recap and returns its id.
//
// The recap is left in state 'pending': it is stored, it is provable, and it is
// unreachable at its URL until a human approves it. Nothing in this package
// publishes anything.
func GenerateRecap(ctx context.Context, deps Deps, sessionID int64) (int64, error) {
	if err := deps.validate(); err != nil {
		return 0, err
	}

	// --- cost cap 1: the watched-channel limit, before anything is read.
	watched, err := deps.Store.WatchedChannels(ctx)
	if err != nil {
		return 0, fmt.Errorf("recap: listing watched channels: %w", err)
	}
	if len(watched) > deps.Limits.MaxWatchedChannels {
		return 0, fmt.Errorf("%w: %d watched, cap is %d",
			ErrChannelCapExceeded, len(watched), deps.Limits.MaxWatchedChannels)
	}

	// --- cost cap 2: the per-day budget. Spent at reservation, not at
	// completion, because money is spent by starting the work.
	//
	// Now() is the BUDGET day and nothing else. The date the recap lives at is
	// the session's own local date, in the channel's timezone, which BeginRecap
	// copies from the sessions row.
	recap, err := deps.Store.BeginRecap(ctx, sessionID, deps.Now(), deps.Limits.MaxRecapsPerDay)
	if err != nil {
		return 0, fmt.Errorf("recap: reserving a recap for session %d: %w", sessionID, err)
	}
	if recap.State == "ready" || recap.State == "withdrawn" {
		return recap.ID, fmt.Errorf("%w: recap %d is %s", ErrRecapAlreadyPublished, recap.ID, recap.State)
	}

	var channel store.Channel
	for _, c := range watched {
		if c.ID == recap.ChannelID {
			channel = c
			break
		}
	}
	if channel.ID == 0 {
		return recap.ID, failRecap(ctx, deps, recap.ID,
			fmt.Errorf("%w: channel %d", ErrChannelNotWatched, recap.ChannelID))
	}

	if err := generate(ctx, deps, recap, channel, sessionID); err != nil {
		return recap.ID, failRecap(ctx, deps, recap.ID, err)
	}
	return recap.ID, nil
}

// failRecap records the cause on the recap row and returns the original error.
//
// A failed recap is a LOGGED FAILURE, not a half-rendered page: the state
// change is what keeps it off its URL, and the cause is what makes the failure
// explainable later. A failure while recording the failure is joined to the
// original rather than replacing it — losing the real cause to a bookkeeping
// error is exactly the silent failure the project forbids.
func failRecap(ctx context.Context, deps Deps, recapID int64, cause error) error {
	if err := deps.Store.FailRecap(ctx, recapID, cause.Error()); err != nil {
		return errors.Join(cause, fmt.Errorf("recap: also failed to record the failure: %w", err))
	}
	return cause
}

func generate(ctx context.Context, deps Deps, recap store.Recap, channel store.Channel, sessionID int64) error {
	// The channel's own calibration, layered over the deployment baseline, and
	// resolved first: a config that does not parse fails the recap before a
	// single row is read rather than running the room on settings nobody chose.
	cfg, err := deps.Config.WithOverrides(channel.PrefilterConfig)
	if err != nil {
		return fmt.Errorf("recap: channel %d prefilter config: %w", channel.ID, err)
	}

	ordinal, captured, err := deps.Store.SessionOrdinal(ctx, channel.ID, sessionID)
	if err != nil {
		return fmt.Errorf("recap: placing session %d in its channel's history: %w", sessionID, err)
	}

	// recap.LocalDate is the session's channel-local date, so tenure and gap
	// days are measured from the night that was streamed rather than from the
	// day somebody happened to run the generator.
	target := TargetSession{Ordinal: ordinal, Date: recap.LocalDate}
	tier := TierFor(target.PriorSessions())

	msgs, err := deps.Store.RecapCandidates(ctx, sessionID, deps.Limits.MinAuthorMessages)
	if err != nil {
		return fmt.Errorf("recap: loading candidates for session %d: %w", sessionID, err)
	}
	if len(msgs) == 0 {
		return fmt.Errorf("%w: session %d has nothing quotable", ErrTooThin, sessionID)
	}

	// --- scoring, before the model sees anything.
	history, err := deps.Store.AuthorHistory(ctx, channel.ID, ordinal)
	if err != nil {
		return fmt.Errorf("recap: loading author history for channel %d: %w", channel.ID, err)
	}

	// Who was in the room, unthresholded. The candidate set is a set for the
	// MODEL to read and is filtered accordingly; "people in chat" is a claim
	// about the room, and the two are different populations.
	attendance, err := deps.Store.SessionAttendance(ctx, sessionID)
	if err != nil {
		return fmt.Errorf("recap: loading attendance for session %d: %w", sessionID, err)
	}
	tonight := map[string]int{}
	handles := map[string]string{}
	for _, m := range msgs {
		tonight[m.AuthorKey]++
		handles[m.AuthorKey] = m.AuthorHandle
	}
	sigs := deriveAllSignals(history, tonight, target)

	scores := map[string]float64{}
	firstTimers := map[string]bool{}
	ranked := make([]Signals, 0, len(sigs))
	for _, s := range sigs {
		ranked = append(ranked, s)
	}
	for _, a := range RankAuthors(ranked, target.PriorSessions(), deps.Weights) {
		scores[a.Handle] = a.Score
		if a.Signals.FirstTimeSpeaker {
			firstTimers[a.Handle] = true
		}
	}

	// The opt-out registry is consulted a SECOND time here, on a different code
	// path from the SQL filter inside RecapCandidates. Forgetting one of two
	// independent checks is the likely failure; forgetting both is not.
	optedOut := map[string]bool{}
	for key := range tonight {
		out, err := deps.Store.IsOptedOut(ctx, channel.Platform, key, channel.ID)
		if err != nil {
			return fmt.Errorf("recap: checking the opt-out registry for %q: %w", key, err)
		}
		if out {
			optedOut[key] = true
		}
	}

	candidates := make([]Candidate, 0, len(msgs))
	for _, m := range msgs {
		c, ok := NewCandidate(m.ID, m.Message)
		if !ok {
			continue
		}
		c.AuthorScore = scores[m.AuthorKey]
		candidates = append(candidates, c)
	}

	// A message somebody asked us to remove is never offered to the model
	// again. Without this the deterministic selection re-picks it, SaveRecap
	// refuses the whole transaction, and a yank turns into a recap that can
	// never be regenerated -- a removal request making things worse.
	yanked, err := deps.Store.YankedMessageIDs(ctx, sessionID)
	if err != nil {
		return fmt.Errorf("recap: reading yanked quotes of session %d: %w", sessionID, err)
	}

	facts := SessionFacts{
		StreamerKey:       ingest.AuthorKey(channel.PlatformChannelID),
		OptedOut:          optedOut,
		Yanked:            yanked,
		FirstTimeSpeakers: firstTimers,
		Tier:              tier,
	}
	res, err := Prefilter(candidates, facts, cfg)
	if err != nil {
		// Too thin is a clean decline, not a crash, and it happens without any
		// model call. A three-quote recap from a dead stream is sadder than no
		// recap at all.
		return err
	}

	// --- the one batched call.
	timingExact := allTimingExact(msgs)
	req, err := BuildRequest(PromptInput{
		Model:     deps.Model,
		MaxTokens: SelectionMaxTokens,
		Channel: ChannelFacts{
			Handle:          channel.PlatformChannelID,
			DisplayName:     channel.DisplayName,
			Tier:            tier,
			StreamsCaptured: captured,
		},
		Session: SessionBrief{
			Buckets:         cfg.Buckets,
			DurationMinutes: spanMinutes(res.Kept),
			TimingExact:     timingExact,
			DistinctHandles: res.DistinctHandles,
		},
		Authors:    authorFacts(res.Kept, sigs, handles),
		Candidates: res.Kept,
	})
	if err != nil {
		return err
	}
	// The prefilter estimated over its own tab-separated form; this is the
	// assembled request, and this is the number that binds.
	if req.EstimatedTokens > HardRequestCeiling {
		return fmt.Errorf("%w: %d tokens", ErrPromptTooLarge, req.EstimatedTokens)
	}

	selection, usage, err := deps.Selector.Select(ctx, req)
	if err != nil {
		return fmt.Errorf("recap: selection call: %w", err)
	}

	hydrated, err := Hydrate(selection, req.Sent,
		provenanceFrom(ctx, deps.Store),
		func(key string) (bool, error) { return deps.Store.IsOptedOut(ctx, channel.Platform, key, channel.ID) })
	if err != nil {
		return err
	}

	// --- the independent second call, over what was actually chosen.
	quotes := hydrated.Quotes()
	ids := make([]string, 0, len(quotes))
	for _, q := range quotes {
		ids = append(ids, q.ID)
	}
	review, err := BuildReviewRequest(deps.Model, SelectionMaxTokens, req, ids)
	if err != nil {
		return err
	}
	verdicts, reviewUsage, err := deps.Hostile.Review(ctx, review)
	if err != nil {
		return fmt.Errorf("recap: hostile-read call: %w", err)
	}
	usage = usage.Add(reviewUsage)

	admitted, err := ApplyHostileRead(hydrated, verdicts, sigs, tier)
	if err != nil {
		return err
	}
	if admitted.MessageOfTheNight == nil {
		return fmt.Errorf("%w: nothing survived the hostile read", ErrNothingSurvived)
	}

	stats, err := buildStats(statsInput{
		Admitted:    admitted,
		Signals:     sigs,
		Handles:     handles,
		Messages:    msgs,
		Attendance:  attendance,
		LastStream:  priorAttendanceCounts(history, ordinal-1),
		Nameable:    nameableAuthors(res.Kept, req.Sent, admitted),
		Tier:        tier,
		TimingExact: timingExact,
	})
	if err != nil {
		return err
	}

	recap.Model = deps.Model
	recap.CandidateSetSHA = req.CandidateSetSHA[:]
	promptSHA := systemPromptSHA(req)
	recap.SystemPromptSHA = promptSHA[:]
	recap.InputTokens = usage.InputTokens
	recap.OutputTokens = usage.OutputTokens
	recap.CostUSD = usage.CostUSD
	recap.RejectionCount = len(admitted.Rejections)
	recap.Stats = stats

	return deps.Store.SaveRecap(ctx, recap, storeQuotes(admitted, sigs, verdicts, tier))
}

// provenanceFrom reads a message back for verification. A missing message is
// "not found", not an error: retention prunes, and a pruned message is simply
// no longer quotable.
func provenanceFrom(ctx context.Context, db Store) ProvenanceFunc {
	return func(id int64) (Provenance, bool, error) {
		m, err := db.MessageByID(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			return Provenance{}, false, nil
		}
		if err != nil {
			return Provenance{}, false, err
		}
		return Provenance{
			MessageID:    m.ID,
			AuthorHandle: m.AuthorHandle,
			AuthorKey:    m.AuthorKey,
			Text:         m.Text,
			SentAt:       m.SentAt,
			Quotable:     m.Quotable(),
		}, true, nil
	}
}

// deriveAllSignals turns stored presence rows into one Signals per handle that
// spoke tonight.
func deriveAllSignals(history []store.AuthorSession, tonight map[string]int, target TargetSession) map[string]Signals {
	byAuthor := map[string]*HandleHistory{}
	for _, a := range history {
		h, ok := byAuthor[a.AuthorKey]
		if !ok {
			h = &HandleHistory{Handle: a.AuthorKey}
			byAuthor[a.AuthorKey] = h
		}
		h.Sessions = append(h.Sessions, Attendance{
			SessionOrdinal: a.SessionOrdinal,
			Date:           a.SessionDate,
			MessageCount:   a.MessageCount,
		})
	}

	out := make(map[string]Signals, len(tonight))
	for key, n := range tonight {
		h := HandleHistory{Handle: key}
		if prior, ok := byAuthor[key]; ok {
			h = *prior
		}
		out[key] = DeriveSignals(h, target, n)
	}
	return out
}

// authorFacts hoists standing out of the message lines, for the handles that
// actually appear in the candidate set.
func authorFacts(cs []Candidate, sigs map[string]Signals, handles map[string]string) []AuthorFact {
	seen := map[string]bool{}
	var out []AuthorFact
	for _, c := range cs {
		if seen[c.AuthorKey] {
			continue
		}
		seen[c.AuthorKey] = true
		s := sigs[c.AuthorKey]
		display := handles[c.AuthorKey]
		if display == "" {
			display = c.Handle
		}
		out = append(out, AuthorFact{
			Handle:       display,
			Standing:     BucketFor(s),
			SessionsSeen: s.SessionsSeen,
			FirstTime:    s.FirstTimeSpeaker,
			Returning:    s.ReturnedAfterGap,
			AwayStreams:  awayStreams(s),
		})
	}
	return out
}

func awayStreams(s Signals) int {
	if !s.ReturnedAfterGap {
		return 0
	}
	return s.GapSessions
}

// allTimingExact reports whether every message in the session carries a real
// send time.
//
// Derived from the messages rather than read from sessions.timing_quality on
// purpose: the stats blob is frozen onto the recap, and it must describe the
// data the recap was built from. One inexact message makes the whole session
// approximate, which is what makes the page omit the peak and the turn instead
// of inferring them from capture time.
func allTimingExact(msgs []store.Message) bool {
	for _, m := range msgs {
		if !m.SentAtExact {
			return false
		}
	}
	return len(msgs) > 0
}

func spanMinutes(cs []Candidate) int {
	if len(cs) == 0 {
		return 0
	}
	first, last := cs[0].SentAt, cs[0].SentAt
	for _, c := range cs {
		if c.SentAt.Before(first) {
			first = c.SentAt
		}
		if c.SentAt.After(last) {
			last = c.SentAt
		}
	}
	return int(last.Sub(first) / time.Minute)
}

func systemPromptSHA(req Request) [32]byte {
	var b []byte
	for _, block := range req.System {
		b = append(b, block.Text...)
		b = append(b, '\n')
	}
	return sha256.Sum256(b)
}

// sortedKeys iterates a map in a fixed order. Every map read on the way to a
// page goes through this: a recap that reshuffles between two runs over the
// same log would be untrustworthy in exactly the way attribution is meant to
// prevent.
func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// storeQuotes turns the admitted selection into rows.
//
// Standing is templated from integers by StandingText and the model never
// touches that path. Text and TextSHA256 come from the candidate, which came
// byte-for-byte from the message; store.SaveRecap proves both again against the
// row before anything is written.
func storeQuotes(h Hydrated, sigs map[string]Signals, verdicts map[string]Verdict, tier CorpusTier) []store.RecapQuote {
	var out []store.RecapQuote
	for _, q := range h.Quotes() {
		s := sigs[q.Candidate.AuthorKey]
		sha := q.Candidate.TextSHA256
		out = append(out, store.RecapQuote{
			MessageID:      q.Candidate.MessageID,
			Slot:           string(q.Slot),
			Rank:           q.Rank,
			AuthorHandle:   q.Candidate.Handle,
			AuthorKey:      q.Candidate.AuthorKey,
			Text:           q.Candidate.Text,
			TextSHA256:     sha[:],
			SentAt:         q.Candidate.SentAt,
			Standing:       StandingText(BadgeFor(s, tier)),
			HostileVerdict: string(verdicts[q.ID]),
		})
	}
	return out
}

// --- stats ----------------------------------------------------------------

// recapStats is the JSON written to recaps.stats. internal/web reads the same
// shape; the two are joined by the column and by nothing else, so the field
// names here are a contract.
//
// There is deliberately no field for raw view count. That number is already
// everywhere and makes people feel worse, so it is absent from the type rather
// than merely unset.
type recapStats struct {
	TimingQuality string `json:"timing_quality"`

	UniqueChatters     int `json:"unique_chatters"`
	DurationMinutes    int `json:"duration_minutes"`
	ReturningChatters  int `json:"returning_chatters"`
	LastStreamChatters int `json:"last_stream_chatters"`

	CameBack  []statPerson `json:"came_back,omitempty"`
	NewVoices []statPerson `json:"new_voices,omitempty"`
	Streaks   []statStreak `json:"streaks,omitempty"`

	Peak *statMoment `json:"peak,omitempty"`
	Turn *statMoment `json:"turn,omitempty"`
}

// AuthorKey is carried on every named viewer, not only on quotes. Being named
// in "who came back" is being published just as much as being quoted is, and
// Handle is a display string that cannot be matched against the opt-out
// registry.
type statPerson struct {
	Handle    string `json:"handle"`
	AuthorKey string `json:"author_key"`
	AwayDays  int    `json:"away_days,omitempty"`
}

type statStreak struct {
	Handle    string `json:"handle"`
	AuthorKey string `json:"author_key"`
	Attended  int    `json:"attended"`
	Of        int    `json:"of"`
}

type statMoment struct {
	At                time.Time `json:"at"`
	MessagesPerMinute int       `json:"messages_per_minute"`
}

// maxNamedPeople caps each named section. A list of forty names is not a
// section anybody reads, and the page has to stay screenshot-legible.
const maxNamedPeople = 6

// statsInput is everything buildStats needs.
//
// A struct rather than nine positional arguments, because two of them are
// author populations that look alike and mean different things: Attendance is
// everyone who was in the room, Nameable is the much smaller set the page may
// print a name for.
type statsInput struct {
	Admitted   Hydrated
	Signals    map[string]Signals
	Handles    map[string]string
	Messages   []store.Message
	Attendance []store.AuthorSession
	LastStream map[string]bool
	Nameable   map[string]bool

	Tier        CorpusTier
	TimingExact bool
}

// nameableAuthors is who the page may print a name for.
//
// Being named under "new voices" is a warm claim about a person, and the
// candidate set is not evidence for it: someone whose every message the model
// excluded, or the hostile read refused, said nothing the page should be
// celebrating. On a bad night that is five drive-by insults filling the section
// alphabetically and crowding out the two people who said something real.
//
// The model's exclusion list is used ONLY as a veto here. It can remove a name
// and can never add one, no reason of the model's reaches the page, and PROJECT
// 6.3 still holds: she is never shown what was filtered, only a shorter list.
//
// A message that survived is never a veto, even when a rejection mentions it —
// a cross-section duplicate is rejected in the lower slot and rendered in the
// higher one, and its author is plainly nameable.
func nameableAuthors(kept []Candidate, sent map[string]Candidate, h Hydrated) map[string]bool {
	surviving := map[int64]bool{}
	for _, q := range h.Quotes() {
		surviving[q.Candidate.MessageID] = true
	}

	refused := map[int64]bool{}
	mark := func(id string) {
		c, ok := sent[id]
		if ok && !surviving[c.MessageID] {
			refused[c.MessageID] = true
		}
	}
	for _, e := range h.Excluded {
		mark(e.ID)
	}
	for _, r := range h.Rejections {
		mark(r.ID)
	}

	out := map[string]bool{}
	for _, c := range kept {
		if !refused[c.MessageID] {
			out[c.AuthorKey] = true
		}
	}
	return out
}

// namedEntry is one candidate for a named section, with the number that decides
// whether it earns one of the six places.
type namedEntry struct {
	key      string
	person   statPerson
	streak   statStreak
	strength int
}

// takeStrongest sorts by strength and keeps the top maxNamedPeople.
//
// Strength, not the alphabet. The cap used to fall on an author-key ordering,
// which meant a three-stream streak was printed and a twenty-one-stream streak
// was not — the page contradicting the standing line beside its own quote.
// Ordering by claim with the author key as the tiebreak is exactly as
// reproducible, which is the only property the alphabet was there for.
func takeStrongest(entries []namedEntry) []namedEntry {
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].strength != entries[j].strength {
			return entries[i].strength > entries[j].strength
		}
		return entries[i].key < entries[j].key
	})
	if len(entries) > maxNamedPeople {
		entries = entries[:maxNamedPeople]
	}
	return entries
}

// buildStats assembles the numbers around the quotes. Every one of them is
// computed here from integers; nothing in this function consults the model, and
// none of the model's exclusion reasons is reachable from the result.
func buildStats(in statsInput) (json.RawMessage, error) {
	// Presence comes from the attendance rows, not from the candidate set. The
	// candidate set is thresholded for the model's benefit, and counting it
	// would print "11 people in chat" for a stream 18 people spoke in — and
	// would take the same numerator against an unthresholded denominator for
	// "back from last stream", which is two different populations in one ratio.
	present := make(map[string]bool, len(in.Attendance))
	returning := 0
	for _, a := range in.Attendance {
		if present[a.AuthorKey] {
			continue
		}
		present[a.AuthorKey] = true
		if in.LastStream[a.AuthorKey] {
			returning++
		}
	}

	stats := recapStats{
		TimingQuality:      timingName(in.TimingExact),
		UniqueChatters:     len(present),
		DurationMinutes:    messageSpanMinutes(in.Messages),
		ReturningChatters:  returning,
		LastStreamChatters: len(in.LastStream),
	}

	// Iterated in author-key order so the input to the sort is fixed: a recap
	// that reshuffled between two runs over one log would be untrustworthy in
	// exactly the way attribution is meant to prevent.
	var cameBack, newVoices, streaks []namedEntry
	for _, key := range sortedKeys(in.Signals) {
		if !in.Nameable[key] {
			continue
		}
		s := in.Signals[key]
		// Signals are keyed and named by the FOLDED author key, because that is
		// the join key for identity and opt-outs. The page shows the handle as
		// it was displayed, so the display handle is looked up here rather than
		// letting a folded key onto the page under somebody's name.
		display := in.Handles[key]
		if display == "" {
			display = s.Handle
		}

		if AllowsSection(in.Tier, SectionWhoCameBack) && s.ReturnedAfterGap {
			cameBack = append(cameBack, namedEntry{
				key:      key,
				person:   statPerson{Handle: display, AuthorKey: key, AwayDays: s.GapDays},
				strength: s.GapDays,
			})
		}
		if AllowsSection(in.Tier, SectionNewVoices) && s.FirstTimeSpeaker {
			newVoices = append(newVoices, namedEntry{
				key:      key,
				person:   statPerson{Handle: display, AuthorKey: key},
				strength: s.MessagesThis,
			})
		}
		// Streaks are gated on BadgeFor rather than on a threshold of our own,
		// so the section and the standing line beside a quote can never make
		// two different claims about one person.
		if b := BadgeFor(s, in.Tier); b.Kind == BadgeAttendance || b.Kind == BadgeStreak || b.Kind == BadgeSinceFirstStream {
			streaks = append(streaks, namedEntry{
				key: key,
				streak: statStreak{
					Handle: display, AuthorKey: key,
					Attended: s.SessionsSeen, Of: s.SessionsSinceFirst,
				},
				strength: s.SessionsSeen,
			})
		}
	}

	for _, e := range takeStrongest(cameBack) {
		stats.CameBack = append(stats.CameBack, e.person)
	}
	for _, e := range takeStrongest(newVoices) {
		stats.NewVoices = append(stats.NewVoices, e.person)
	}
	for _, e := range takeStrongest(streaks) {
		stats.Streaks = append(stats.Streaks, e.streak)
	}

	// The peak and the turn are omitted rather than inferred when the clock
	// cannot be trusted. On a Bmiss capture the order of messages is real and
	// the wall clock is a capture time, so "peaked at 21:14" would present a
	// guess as an observation.
	if in.TimingExact {
		if in.Admitted.Peak != nil {
			stats.Peak = &statMoment{
				At:                in.Admitted.Peak.Candidate.SentAt,
				MessagesPerMinute: ratePerMinute(in.Messages, in.Admitted.Peak.Candidate.SentAt),
			}
		}
		if in.Admitted.Turn != nil {
			stats.Turn = &statMoment{
				At:                in.Admitted.Turn.Anchor.Candidate.SentAt,
				MessagesPerMinute: ratePerMinute(in.Messages, in.Admitted.Turn.Anchor.Candidate.SentAt),
			}
		}
	}

	raw, err := json.Marshal(stats)
	if err != nil {
		return nil, fmt.Errorf("recap: serialising stats: %w", err)
	}
	return raw, nil
}

// priorAttendanceCounts is the set of handles present in one earlier session.
// It is what "returning viewers vs last stream" is measured against, and it is
// the only stat on the page that compares two streams.
func priorAttendanceCounts(history []store.AuthorSession, ordinal int) map[string]bool {
	out := map[string]bool{}
	if ordinal < 1 {
		return out
	}
	for _, a := range history {
		if a.SessionOrdinal == ordinal {
			out[a.AuthorKey] = true
		}
	}
	return out
}

// ratePerMinute counts messages in the minute centred on at.
//
// It is a rate over the QUOTABLE messages we loaded, not over raw chat, and so
// it under-reports a busy room. Under-reporting is the honest direction: the
// number on the page is one we can point at rows for.
func ratePerMinute(msgs []store.Message, at time.Time) int {
	from, to := at.Add(-30*time.Second), at.Add(30*time.Second)
	n := 0
	for _, m := range msgs {
		if !m.SentAt.Before(from) && m.SentAt.Before(to) {
			n++
		}
	}
	return n
}

func messageSpanMinutes(msgs []store.Message) int {
	if len(msgs) == 0 {
		return 0
	}
	first, last := msgs[0].SentAt, msgs[0].SentAt
	for _, m := range msgs {
		if m.SentAt.Before(first) {
			first = m.SentAt
		}
		if m.SentAt.After(last) {
			last = m.SentAt
		}
	}
	return int(last.Sub(first) / time.Minute)
}
