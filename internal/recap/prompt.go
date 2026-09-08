// The one batched request: system rules, per-channel calibration, then the
// whole session as a candidate set. One call per recap, never one per message —
// context is what makes sarcasm and in-jokes legible, and per-message
// classification would cost fifty times as much to be worse.

package recap

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// SystemBlock is one system-prompt block. CacheBreakpoint marks it as a prompt
// cache boundary.
//
// Be honest about what caching buys here: at fifty recaps a day against a
// five-minute cache TTL, essentially every request is a cache miss and the
// saving is close to zero. The breakpoints stay for one reason only — they
// force the stable-then-variable ordering, so the global rules cannot drift
// into the per-channel block and the per-channel block cannot drift into the
// candidate list. That ordering is worth having on its own.
type SystemBlock struct {
	Text            string `json:"text"`
	CacheBreakpoint bool   `json:"cache_breakpoint"`
}

// ToolSpec is the forced tool.
type ToolSpec struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Schema      map[string]any `json:"schema"`
}

// Request is one fully assembled model request, and the record of what was
// sent. It is built offline and can be diffed, hashed and golden-tested without
// any network at all.
type Request struct {
	Model     string        `json:"model"`
	MaxTokens int           `json:"max_tokens"`
	System    []SystemBlock `json:"system"`
	User      string        `json:"user"`
	Tool      ToolSpec      `json:"tool"`

	// Sent is the id -> candidate map ACTUALLY SENT. Hydrate checks membership
	// against this map and against nothing else: an id the model returns is
	// valid if and only if it names a line that was in this request.
	Sent map[string]Candidate `json:"-"`

	// Order is Sent's keys in the order they appear in the prompt.
	Order []string `json:"-"`

	// CandidateSetSHA is the hash of the candidate lines. It keys the recorded
	// fixtures and is stored on the recap row, so a recap can be tied back to
	// the exact set that produced it.
	CandidateSetSHA [32]byte `json:"-"`

	EstimatedTokens int `json:"-"`
}

// StandingBucket is how a viewer's standing is described to the model.
//
// A BUCKET, never a raw score. Sending "0.734" would invite the model to
// re-sort by our number instead of reading the messages, which defeats the
// division of labour the whole design rests on: ranking happens server-side and
// the model exercises judgement over a pre-ranked set.
type StandingBucket string

const (
	StandingNew        StandingBucket = "new"
	StandingOccasional StandingBucket = "occasional"
	StandingRegular    StandingBucket = "regular"
	StandingCore       StandingBucket = "core"
)

// BucketFor places a handle in a standing bucket.
//
// The thresholds are deliberately coarse. On a thin corpus every handle lands
// in "new" because every handle genuinely is new, so no tier gate is needed
// here — the arithmetic already tells the truth.
func BucketFor(s Signals) StandingBucket {
	switch {
	case s.SessionsSeen >= 10 && s.LoyaltyRate >= 0.6:
		return StandingCore
	case s.SessionsSeen >= 4 && s.LoyaltyRate >= 0.25:
		return StandingRegular
	case s.SessionsSeen >= 2:
		return StandingOccasional
	default:
		return StandingNew
	}
}

// ChannelFacts is the per-channel calibration block's input.
type ChannelFacts struct {
	Handle          string
	DisplayName     string
	Tier            CorpusTier
	StreamsCaptured int
}

// SessionBrief is what the model is told about tonight, other than the chat.
type SessionBrief struct {
	Buckets         int
	DurationMinutes int
	TimingExact     bool
	DistinctHandles int
}

// AuthorFact is one author's standing, HOISTED out of the message lines.
//
// Repeating "kai_wr, regular, 47 streams" on every one of kai's forty messages
// costs roughly 20-25% of the candidate budget for information that does not
// change within a session. Hoisting it into its own section is the cheapest
// real saving available here, and it also stops the model treating standing as
// a per-message property.
type AuthorFact struct {
	Handle       string         `json:"who"`
	Standing     StandingBucket `json:"standing"`
	SessionsSeen int            `json:"streams_seen"`
	FirstTime    bool           `json:"first_time,omitempty"`
	Returning    bool           `json:"returning,omitempty"`
	AwayStreams  int            `json:"away_streams,omitempty"`
}

// PromptInput is everything BuildRequest needs. Nothing is looked up inside.
type PromptInput struct {
	Model      string
	MaxTokens  int
	Channel    ChannelFacts
	Session    SessionBrief
	Authors    []AuthorFact
	Candidates []Candidate
}

// candidateLine is one candidate as the model sees it.
//
// Real handles are sent, not aliases. Handles appear INSIDE message text — "kai
// is right", "@anaya same" — and aliasing the author column while leaving the
// text alone would break every in-joke and every reply the model needs to read
// a message correctly. Opted-out handles never reach here at all: prefilter S1
// removed them before anything was assembled.
//
// Keys are short because every byte is paid for on every line. `t` is seconds
// from the first candidate, `b` is the temporal bucket (the turn is expressed
// in buckets, so the model cannot find one without them), `e` is the echo count
// — how many identical messages collapsed into this one, which is what makes a
// peak legible after dedupe.
type candidateLine struct {
	ID   string `json:"id"`
	T    int    `json:"t"`
	B    int    `json:"b"`
	Who  string `json:"who"`
	Echo int    `json:"e,omitempty"`
	Text string `json:"text"`
}

// BuildRequest assembles the single request for one session.
//
// Deterministic by construction: candidates are sorted by sent-at then message
// id, ids are assigned in that order, authors are sorted by handle, and every
// JSON object here has a fixed field order. Two runs over one log produce
// byte-identical requests, which is what makes the golden-request test able to
// catch an accidental prompt edit.
func BuildRequest(in PromptInput) (Request, error) {
	if len(in.Candidates) == 0 {
		return Request{}, fmt.Errorf("%w: nothing to send", ErrTooThin)
	}
	if len(in.Candidates) > MaxCandidateID {
		return Request{}, fmt.Errorf("%w: %d candidates, ids run out at %d",
			ErrTooManyCandidates, len(in.Candidates), MaxCandidateID)
	}

	ordered := make([]Candidate, len(in.Candidates))
	copy(ordered, in.Candidates)
	slices.SortStableFunc(ordered, byTimeThenID)

	sent := make(map[string]Candidate, len(ordered))
	order := make([]string, 0, len(ordered))
	var lines strings.Builder
	for i, c := range ordered {
		id := "c" + strconv.Itoa(i+1)
		sent[id] = c
		order = append(order, id)

		// The budget stage costs candidates through this same function, so the
		// number the trim decided on is the number that is sent.
		line, err := WireLine(id, c)
		if err != nil {
			return Request{}, fmt.Errorf("recap: serialising candidate %d: %w", c.MessageID, err)
		}
		lines.Write(line)
		lines.WriteByte('\n')
	}

	authors := make([]AuthorFact, len(in.Authors))
	copy(authors, in.Authors)
	slices.SortStableFunc(authors, func(a, b AuthorFact) int { return strings.Compare(a.Handle, b.Handle) })
	authorLines, err := jsonLines(authors)
	if err != nil {
		return Request{}, err
	}

	sessionLine, err := json.Marshal(struct {
		Channel    string `json:"channel"`
		Captured   int    `json:"streams_captured"`
		Corpus     string `json:"corpus"`
		Buckets    int    `json:"buckets"`
		Minutes    int    `json:"duration_minutes"`
		Timing     string `json:"timing"`
		Handles    int    `json:"distinct_handles"`
		Candidates int    `json:"candidates"`
	}{
		Channel:    in.Channel.Handle,
		Captured:   in.Channel.StreamsCaptured,
		Corpus:     tierName(in.Channel.Tier),
		Buckets:    in.Session.Buckets,
		Minutes:    in.Session.DurationMinutes,
		Timing:     timingName(in.Session.TimingExact),
		Handles:    in.Session.DistinctHandles,
		Candidates: len(ordered),
	})
	if err != nil {
		return Request{}, fmt.Errorf("recap: serialising the session block: %w", err)
	}

	user := "SESSION\n" + string(sessionLine) + "\n\nAUTHORS\n" + authorLines +
		"\nCANDIDATES\n" + lines.String()

	req := Request{
		Model:     in.Model,
		MaxTokens: in.MaxTokens,
		System: []SystemBlock{
			{Text: globalRules, CacheBreakpoint: true},
			{Text: calibrationBlock(in.Channel, in.Session), CacheBreakpoint: true},
		},
		User: user,
		Tool: ToolSpec{
			Name:        SubmitRecapToolName,
			Description: submitRecapDescription,
			Schema:      SubmitRecapSchema(),
		},
		Sent:            sent,
		Order:           order,
		CandidateSetSHA: sha256.Sum256([]byte(lines.String())),
	}
	req.EstimatedTokens = req.estimateTokens()
	return req, nil
}

// estimateTokens counts the bytes that will actually be sent, not an
// approximation of them.
//
// The prefilter's own estimate is taken over the same candidate serialisation
// plus a bound on everything else in the request, so the two now agree to
// within the pessimism each side adds. This is still the number that binds:
// the pipeline checks it against HardRequestCeiling before the request leaves.
func (r Request) estimateTokens() int {
	total := len(r.User)
	for _, b := range r.System {
		total += len(b.Text)
	}
	schema, err := json.Marshal(r.Tool)
	if err == nil {
		total += len(schema)
	}
	return EstimateTokens(make([]byte, total))
}

// echoIfNotable omits the echo count when it is 1, which is most lines. One
// byte times two thousand lines is worth the conditional.
// byTimeThenID is the canonical candidate order: when the message was sent,
// then the message id. Deterministic, and the same order the prefilter's budget
// stage leaves the set in.
func byTimeThenID(a, b Candidate) int {
	if !a.SentAt.Equal(b.SentAt) {
		return a.SentAt.Compare(b.SentAt)
	}
	return cmp.Compare(a.MessageID, b.MessageID)
}

func echoIfNotable(n int) int {
	if n <= 1 {
		return 0
	}
	return n
}

func jsonLines[T any](items []T) (string, error) {
	var b strings.Builder
	for _, it := range items {
		line, err := json.Marshal(it)
		if err != nil {
			return "", fmt.Errorf("recap: serialising a prompt line: %w", err)
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	return b.String(), nil
}

func tierName(t CorpusTier) string {
	switch t {
	case TierMature:
		return "mature"
	case TierUsable:
		return "usable"
	case TierEmerging:
		return "emerging"
	default:
		return "none"
	}
}

func timingName(exact bool) string {
	if exact {
		return "exact"
	}
	return "approximate"
}

// calibrationBlock is block B: what is true of THIS room.
//
// Per-channel calibration matters because warmth looks different in a chess
// channel and a Rust channel (PROJECT.md §6.3). Everything in here is derived
// from counters, never written by hand per channel, so it cannot drift into a
// place where somebody's opinion about a streamer gets typed into a prompt.
func calibrationBlock(ch ChannelFacts, s SessionBrief) string {
	var b strings.Builder
	b.WriteString("This room:\n")
	fmt.Fprintf(&b, "- The streamer's handle is %s. Messages addressed to her are normal; messages addressed to other viewers are not on the page.\n", ch.Handle)
	fmt.Fprintf(&b, "- We have captured %d of her streams. Corpus depth: %s.\n", ch.StreamsCaptured, tierName(ch.Tier))

	switch {
	case ch.Tier < TierEmerging:
		b.WriteString("- There is almost no history here, so every viewer's standing reads as \"new\". That is the truth, not missing data. Judge the messages on what they say.\n")
	case ch.Tier < TierMature:
		b.WriteString("- History is shallow. \"regular\" here means a handful of streams, not years. Weight what a message says more heavily than who said it.\n")
	default:
		b.WriteString("- History is deep enough to trust. A \"core\" viewer has genuinely been turning up for months.\n")
	}

	if !s.TimingExact {
		b.WriteString("- Timing is approximate: the order of messages is trustworthy, the clock is not. Choose the peak and the turn from the SHAPE of the conversation, not from the second offsets.\n")
	}
	fmt.Fprintf(&b, "- The session is divided into %d equal-duration buckets, numbered 0 to %d. The turn is expressed in those buckets.\n", s.Buckets, s.Buckets-1)
	return b.String()
}

// globalRules is block A: what is true of every recap, forever.
//
// It is a constant rather than a template on purpose. Anything that varies per
// channel belongs in block B, and anything that varies per session belongs in
// the user turn; a rule that can be parameterised is a rule that can be
// parameterised away.
const globalRules = `You are selecting the warmest real messages from one stream's chat so the streamer can read them after going offline.

WHAT YOU DO
You select and you order. You never write. You cannot write: the only thing you can return is a submit_recap tool call whose every string is either an id we gave you or a value from a fixed list. There is no field for prose and that is deliberate.

Each message you pick will be displayed ALONE, in large type, on a public page the streamer will screenshot and may share. It will not have the conversation around it. Judge every candidate as it will be seen: isolated.

WHAT TO PICK
- Prefer specific over generic. "you sounded so much happier tonight" beats "great stream".
- Prefer the person over the compliment. A short line from someone who has turned up for months carries more than a paragraph from a stranger. The AUTHORS section tells you who is who.
- Someone speaking for the first time, and someone back after a long absence, are both worth a place if what they said is real.
- Spread the wall across the session. Eight messages from one ten-minute stretch is a worse page than eight from across the night.
- Do not pick the same message twice across sections.

WHAT TO REFUSE
- Anything that could be read as a dig if the reader were having a bad day. "wow you're SO good at this game" and "brave of you to stream this" are insults wearing a compliment's clothes. Exclude them.
- Sarcasm, faint praise, and compliments with a qualifier attached.
- Anything aimed at another viewer rather than at the streamer.
- Anything you are unsure about. Excluding a good message costs one quote she will never know about. Including a bad one is on a page she screenshots. Those are not the same size of mistake.

Affectionate insults between friends ("get destroyed lmao") are real warmth in some rooms and abuse in others. Report what you see; a separate check decides whether it can be shown, using relationship history you do not have.

The exclusion list is for our engineers and is never shown to anyone. Use it honestly.`

const submitRecapDescription = `Submit the selected recap. Every id must be one of the candidate ids given in this request. Do not invent an id, and do not return an id you were not shown.`
