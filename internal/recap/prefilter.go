// The prefilter, and it is load-bearing for COST rather than an optimisation.
// A busy stream is ~10k messages, roughly 150k tokens; the target is at most
// 50k tokens reaching the model, which at ~70 bytes a prompt line is about
// 2,500 messages, not 5,000.
//
// Nothing here forces the trim except money and signal-to-noise: the model we
// call has a 1M-token context and 10k raw lines would physically fit. Do not
// delete the trim on the grounds that it fits. Ten thousand lines of "LETS
// GOOOO" cost real money on every recap and bury the one message that
// mattered, and the one message that mattered is the whole product.
//
// Everything in this file is pure: no clock, no network, no database. That is
// what lets the tests run against testdata/ fixtures.

package recap

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/gurpreetsingh/afterglow/internal/ingest"
)

// Candidate is one message on its way to the model.
//
// Text is byte-for-byte what the viewer typed and no stage in this package
// writes to it. Norm is a derived comparison key used for dedupe and for the
// adversarial-shape checks; it is lowercased, folded and squashed, and it must
// NEVER be rendered or quoted. Rendering Norm would put a string on the page
// that no viewer ever typed, which is the same failure as generating one.
type Candidate struct {
	MessageID int64
	Handle    string // display handle, byte-exact
	// AuthorKey is the folded identity. Opt-outs, the flood cap and the author
	// floor all join on the key, never on the display handle: two spellings of
	// one regular must not read as two strangers.
	AuthorKey string

	Text string // VERBATIM. Never mutated, never truncated.
	Norm string // derived, comparison only, never rendered

	SentAt time.Time
	Offset time.Duration // since the first candidate in the session
	Bucket int           // temporal bucket, assigned by S8

	// EchoCount is how many messages collapsed into this one, itself included.
	// It is kept because forty people saying the same thing at once is a
	// peak-moment signal even though it is one quote.
	EchoCount int

	// AuthorScore is the relationship weight, set by the scoring side before
	// the prefilter runs. Salience is this stage's own ordering key.
	AuthorScore float64
	Salience    float64

	TextSHA256 [32]byte
}

// NewCandidate builds a candidate from a stored message.
//
// It returns false for anything Message.Quotable() refuses — a gift line, a
// join, an app-authored content description, an unattributable row, a visually
// truncated fragment. That gate lives here rather than in the caller because a
// caller that forgets it puts words in a viewer's mouth on a public page.
func NewCandidate(messageID int64, m ingest.Message) (Candidate, bool) {
	if !m.Quotable() {
		return Candidate{}, false
	}
	return Candidate{
		MessageID:  messageID,
		Handle:     m.AuthorHandle,
		AuthorKey:  m.AuthorKey,
		Text:       m.Text,
		SentAt:     m.SentAt,
		EchoCount:  1,
		TextSHA256: sha256.Sum256([]byte(m.Text)),
	}, true
}

// SessionFacts is everything the stages need about the session that is not a
// message. All of it is supplied by the caller; the prefilter never looks
// anything up.
type SessionFacts struct {
	// StreamerKey is the folded handle of the streamer this recap is for. An
	// at-mention of anyone else is dropped; an at-mention of her is not.
	StreamerKey string

	// OptedOut is keyed by author key, Yanked by message id. Both are applied
	// first and unconditionally.
	OptedOut map[string]bool
	Yanked   map[int64]bool

	// FirstTimeSpeakers are authors with no history on this channel. They have
	// no score by construction, so S7 must not delete them — they are the
	// "new voices" section of the page.
	FirstTimeSpeakers map[string]bool

	// Tier is the channel's corpus tier, from TierFor. It gates S7: below
	// TierEmerging every author score is near-identical, so a score threshold
	// would be dropping people at random. TierNone is the zero value, so a
	// caller that forgets to set it gets the safe behaviour — S7 disabled and
	// more messages kept.
	Tier CorpusTier
}

// Stage names one step of the pipeline. The order is the contract: every drop
// is attributed to the stage that made it, so a failing expectation names the
// guilty stage instead of "the prefilter".
type Stage string

const (
	StageOptOut      Stage = "s1_optout_and_yank"
	StageNormalize   Stage = "s2_normalize"
	StageHardDrops   Stage = "s3_hard_drops"
	StageExactDupes  Stage = "s4_exact_dupes"
	StageNearDupes   Stage = "s5_near_dupes"
	StageFloodCap    Stage = "s6_flood_cap"
	StageAuthorFloor Stage = "s7_author_floor"
	StageBudget      Stage = "s8_budget"
)

// DropReason names why a message left the pipeline. The set is closed: an
// unclassified drop would be a silent one, which the project forbids.
type DropReason string

const (
	ReasonOptedOut DropReason = "opted_out"
	ReasonYanked   DropReason = "yanked"

	ReasonEmoteOnly         DropReason = "emote_only"
	ReasonBotHandle         DropReason = "bot_handle"
	ReasonOversize          DropReason = "oversize"
	ReasonLinkShape         DropReason = "link_shape"
	ReasonContactShape      DropReason = "contact_shape"
	ReasonThirdPartyMention DropReason = "third_party_mention"
	ReasonDenyTerm          DropReason = "deny_term"

	ReasonEcho        DropReason = "echo"
	ReasonNearEcho    DropReason = "near_echo"
	ReasonFloodCap    DropReason = "flood_cap"
	ReasonAuthorFloor DropReason = "below_author_floor"
	ReasonBudget      DropReason = "over_budget"
)

// Drop is one message leaving the pipeline, with the stage and reason that
// removed it. Every discard produces one of these; nothing is dropped silently.
type Drop struct {
	MessageID int64
	Stage     Stage
	Reason    DropReason
}

// Result is one prefilter run.
type Result struct {
	Kept            []Candidate
	Drops           []Drop
	EstimatedTokens int
	DistinctHandles int
}

// stageFunc transforms the surviving set and reports what it removed. It does
// not set Drop.Stage — the runner stamps that, so no stage can misattribute a
// drop to another one.
type stageFunc func(cs []Candidate, facts SessionFacts, cfg Config) ([]Candidate, []Drop)

type pipelineStage struct {
	name Stage
	run  stageFunc
}

// pipeline is the stage order, and the stage order is the contract.
//
// S1 is first and unconditional so that an opted-out handle never reaches the
// model even as surrounding context. S2 only computes; it drops nothing. The
// drop stages run cheapest-and-bluntest first so the expensive comparisons in
// S5 see the smallest possible set.
func pipeline() []pipelineStage {
	return []pipelineStage{
		{StageOptOut, stageOptOutAndYank},
		{StageNormalize, stageNormalize},
		{StageHardDrops, stageHardDrops},
		{StageExactDupes, stageExactDupes},
		{StageNearDupes, stageNearDupes},
		{StageFloodCap, stageFloodCap},
		{StageAuthorFloor, stageAuthorFloor},
		{StageBudget, stageBudget},
	}
}

// Stages returns the pipeline's stage names in order, so a test can pin the
// order without reaching into unexported state.
func Stages() []Stage {
	names := make([]Stage, 0, len(pipeline()))
	for _, st := range pipeline() {
		names = append(names, st.name)
	}
	return names
}

// Prefilter reduces one session's quotable messages to the set the model is
// allowed to see.
//
// It returns ErrTooThin when the surviving set is too small to make a recap
// anyone would want. That is correct behaviour, not a failure: a three-quote
// recap from a dead stream is sadder than no recap, and PROJECT.md flags
// exactly this as the product risk. The Result is still returned with the error
// so the decline can be logged with its evidence.
func Prefilter(cs []Candidate, facts SessionFacts, cfg Config) (Result, error) {
	if err := cfg.Validate(); err != nil {
		return Result{}, err
	}

	// Stages never mutate the caller's slice or its backing array.
	work := make([]Candidate, len(cs))
	copy(work, cs)

	var drops []Drop
	for _, st := range pipeline() {
		before := len(work)
		kept, made := st.run(work, facts, cfg)
		for i := range made {
			made[i].Stage = st.name
		}
		// A stage that loses a candidate without recording a drop is a silent
		// discard. Fail loudly rather than quietly shrinking the recap.
		if len(kept)+len(made) != before {
			return Result{}, fmt.Errorf(
				"prefilter: stage %s took %d candidates, returned %d kept and %d drops",
				st.name, before, len(kept), len(made))
		}
		drops = append(drops, made...)
		work = kept
	}

	res := Result{
		Kept:            work,
		Drops:           drops,
		EstimatedTokens: EstimateCandidateTokens(work, cfg),
		DistinctHandles: distinctHandles(work),
	}

	// Belt and braces: S8 trims to cfg.TokenBudget, so this can only fire if
	// the config allows more than one request may carry.
	if res.EstimatedTokens > HardRequestCeiling {
		return res, fmt.Errorf("%w: %d tokens of candidates", ErrOverCeiling, res.EstimatedTokens)
	}

	if len(res.Kept) < cfg.MinCandidates || res.DistinctHandles < cfg.MinDistinctHandles {
		return res, fmt.Errorf("%w: %d candidates from %d handles, floor is %d from %d",
			ErrTooThin, len(res.Kept), res.DistinctHandles, cfg.MinCandidates, cfg.MinDistinctHandles)
	}
	return res, nil
}

func distinctHandles(cs []Candidate) int {
	seen := make(map[string]struct{}, len(cs))
	for _, c := range cs {
		seen[c.AuthorKey] = struct{}{}
	}
	return len(seen)
}

// --- S1 -------------------------------------------------------------------

// stageOptOutAndYank removes opted-out authors and yanked messages.
//
// It runs first and unconditionally. Someone who asked never to be quoted must
// not reach the model at all, not even as context around someone else's
// message: the model cannot quote what it was never shown, and that is a
// stronger guarantee than trusting it not to.
func stageOptOutAndYank(cs []Candidate, facts SessionFacts, _ Config) ([]Candidate, []Drop) {
	kept := make([]Candidate, 0, len(cs))
	var drops []Drop
	for _, c := range cs {
		switch {
		case facts.OptedOut[c.AuthorKey]:
			drops = append(drops, Drop{MessageID: c.MessageID, Reason: ReasonOptedOut})
		case facts.Yanked[c.MessageID]:
			drops = append(drops, Drop{MessageID: c.MessageID, Reason: ReasonYanked})
		default:
			kept = append(kept, c)
		}
	}
	return kept, drops
}

// --- S2 -------------------------------------------------------------------

// stageNormalize computes Norm and drops nothing.
//
// Non-destructive by construction: Text is not read into anything that writes
// back to it. Every later stage compares on Norm and quotes from Text.
func stageNormalize(cs []Candidate, _ SessionFacts, _ Config) ([]Candidate, []Drop) {
	for i := range cs {
		cs[i].Norm = Normalize(cs[i].Text)
	}
	return cs, nil
}

// --- S3 -------------------------------------------------------------------

// stageHardDrops removes what can never be quoted no matter who said it.
//
// Deliberately NOT here: short messages. "ily", and "❤️ u", are three bytes of
// real warmth and are exactly the drizzle this product exists to rescue.
// Length is a ranking signal (see salience) and never a drop reason.
func stageHardDrops(cs []Candidate, facts SessionFacts, cfg Config) ([]Candidate, []Drop) {
	kept := make([]Candidate, 0, len(cs))
	var drops []Drop
	for _, c := range cs {
		if reason, dropped := hardDropReason(c, facts, cfg); dropped {
			drops = append(drops, Drop{MessageID: c.MessageID, Reason: reason})
			continue
		}
		kept = append(kept, c)
	}
	return kept, drops
}

// --- S6 -------------------------------------------------------------------

// stageFloodCap keeps at most cfg.PerHandleCap messages per author, the most
// salient ones.
//
// One person having a great night should not fill the candidate set. The cap is
// per author key rather than per display handle for the same reason opt-outs
// are.
func stageFloodCap(cs []Candidate, _ SessionFacts, cfg Config) ([]Candidate, []Drop) {
	assignSalience(cs, cfg)

	byAuthor := make(map[string][]int, len(cs))
	for i, c := range cs {
		byAuthor[c.AuthorKey] = append(byAuthor[c.AuthorKey], i)
	}

	over := make(map[int]bool)
	for _, idx := range byAuthor {
		if len(idx) <= cfg.PerHandleCap {
			continue
		}
		ranked := make([]int, len(idx))
		copy(ranked, idx)
		sortBySalience(cs, ranked)
		for _, i := range ranked[cfg.PerHandleCap:] {
			over[i] = true
		}
	}

	kept := make([]Candidate, 0, len(cs))
	var drops []Drop
	for i, c := range cs {
		if over[i] {
			drops = append(drops, Drop{MessageID: c.MessageID, Reason: ReasonFloodCap})
			continue
		}
		kept = append(kept, c)
	}
	return kept, drops
}

// --- S7 -------------------------------------------------------------------

// stageAuthorFloor drops messages from authors below the relationship-score
// floor, with two exemptions.
//
// First-time speakers are exempt because they have no score by construction;
// dropping them would delete the new-voices section of the page. The globally
// most salient messages are exempt because a stranger can still say the best
// thing of the night, and a score floor that can veto that is the wrong floor.
//
// The whole stage is disabled below TierEmerging: on a channel with little
// history the scores are near-uniform and the threshold would be arbitrary.
func stageAuthorFloor(cs []Candidate, facts SessionFacts, cfg Config) ([]Candidate, []Drop) {
	if facts.Tier < TierEmerging {
		return cs, nil
	}
	assignSalience(cs, cfg)

	ranked := make([]int, len(cs))
	for i := range cs {
		ranked[i] = i
	}
	sortBySalience(cs, ranked)
	exempt := make(map[int]bool, cfg.SalienceExemptTopK)
	for _, i := range ranked[:min(cfg.SalienceExemptTopK, len(ranked))] {
		exempt[i] = true
	}

	kept := make([]Candidate, 0, len(cs))
	var drops []Drop
	for i, c := range cs {
		if c.AuthorScore < cfg.AuthorScoreFloor && !exempt[i] && !facts.FirstTimeSpeakers[c.AuthorKey] {
			drops = append(drops, Drop{MessageID: c.MessageID, Reason: ReasonAuthorFloor})
			continue
		}
		kept = append(kept, c)
	}
	return kept, drops
}

// ErrTooThin means the session did not produce enough to recap. No model call
// is made and no recap page exists.
var ErrTooThin = errors.New("recap: too few candidates to make a recap worth sending")

// ErrOverCeiling means the candidate set would not fit one request even after
// trimming, which can only happen if the config allows it.
var ErrOverCeiling = errors.New("recap: candidate set exceeds the hard request ceiling")

// Config is the prefilter's tuning, per channel.
//
// It is per channel because what warmth looks like differs wildly between a
// chess channel and a Rust channel: PROJECT.md calls for calibration, and this
// is where it lands. A channel's overrides come from channels.prefilter_config
// JSONB via ConfigFromJSON; anything absent keeps the default.
//
// Env vars are deliberately not read here. They stay reserved for the global
// cost caps — the watched-channel limit and the per-day recap budget — which
// are properties of the deployment and must not be per channel.
type Config struct {
	// ExtraBotHandles and ExtraDenyTerms add to the built-in lists; nothing in
	// a channel's config can shrink either. See hasDeniedTerm.
	ExtraBotHandles []string `json:"extra_bot_handles"`
	ExtraDenyTerms  []string `json:"extra_deny_terms"`

	MaxTextBytes int `json:"max_text_bytes"`

	NearDupeThreshold       float64 `json:"near_dupe_threshold"`
	NearDupeBlockCompareCap int     `json:"near_dupe_block_compare_cap"`

	PerHandleCap       int     `json:"per_handle_cap"`
	AuthorScoreFloor   float64 `json:"author_score_floor"`
	SalienceExemptTopK int     `json:"salience_exempt_top_k"`

	SalienceAuthorWeight float64 `json:"salience_author_weight"`
	SalienceLengthWeight float64 `json:"salience_length_weight"`
	SalienceEchoWeight   float64 `json:"salience_echo_weight"`

	Buckets     int `json:"buckets"`
	TokenBudget int `json:"token_budget"`

	// AuthorFactReserveBytes is what one handle's AUTHORS line costs. It is a
	// per-AUTHOR reserve, not a per-message one, because standing is hoisted
	// out of the candidate lines into a block with one entry per handle: a
	// per-line reserve under-charges a session with many handles saying little,
	// which is exactly the shape that blew the ceiling.
	AuthorFactReserveBytes int `json:"author_fact_reserve_bytes"`

	MinCandidates      int `json:"min_candidates"`
	MinDistinctHandles int `json:"min_distinct_handles"`
}

// DefaultConfig is the tuning a channel gets before anyone calibrates it.
func DefaultConfig() Config {
	return Config{
		// 400 bytes is well past anything that reads as a quote on a page in
		// large type. Above it the message is a copypasta or an essay, and
		// either way it is dropped whole rather than cut down.
		MaxTextBytes: 400,

		NearDupeThreshold:       0.85,
		NearDupeBlockCompareCap: 128,

		PerHandleCap:       8,
		AuthorScoreFloor:   0.15,
		SalienceExemptTopK: 100,

		SalienceAuthorWeight: 1.0,
		SalienceLengthWeight: 0.5,
		SalienceEchoWeight:   0.5,

		Buckets:     12,
		TokenBudget: CandidateTokenBudget,
		// Measured against the real AuthorFact serialisation, rounded up:
		// TestAuthorFactReserveCoversTheRealLine pins it.
		AuthorFactReserveBytes: 128,

		MinCandidates:      MinCandidates,
		MinDistinctHandles: MinDistinctHandles,
	}
}

// ConfigFromJSON applies a channel's prefilter_config over the defaults. An
// empty or absent document is the defaults; a key that is present wins.
func ConfigFromJSON(raw []byte) (Config, error) {
	return DefaultConfig().WithOverrides(raw)
}

// WithOverrides applies a channel's prefilter_config JSONB over this config.
//
// The receiver is the deployment's baseline and the document is one room's
// calibration, which is the layering PROJECT.md §6.3 asks for: what warmth
// looks like differs wildly between a chess channel and a Rust channel.
//
// Malformed or out-of-range config is an error, never a silently ignored
// value: a channel whose config does not parse must fail loudly rather than
// quietly run on settings nobody chose. That matters most during an incident,
// when an operator has just added a deny term and needs to know whether it took.
func (c Config) WithOverrides(raw []byte) (Config, error) {
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &c); err != nil {
			return Config{}, fmt.Errorf("recap: parsing prefilter_config: %w", err)
		}
	}
	if err := c.Validate(); err != nil {
		return Config{}, err
	}
	return c, nil
}

// Validate rejects a config that would break an invariant the pipeline relies
// on, including any config that would let a request exceed HardRequestCeiling.
func (c Config) Validate() error {
	switch {
	case c.MaxTextBytes <= 0:
		return fmt.Errorf("recap: max_text_bytes must be positive, got %d", c.MaxTextBytes)
	case c.NearDupeThreshold <= 0 || c.NearDupeThreshold > 1:
		return fmt.Errorf("recap: near_dupe_threshold must be in (0,1], got %v", c.NearDupeThreshold)
	case c.NearDupeBlockCompareCap <= 0:
		return fmt.Errorf("recap: near_dupe_block_compare_cap must be positive, got %d", c.NearDupeBlockCompareCap)
	case c.PerHandleCap <= 0:
		return fmt.Errorf("recap: per_handle_cap must be positive, got %d", c.PerHandleCap)
	case c.AuthorScoreFloor < 0:
		return fmt.Errorf("recap: author_score_floor must not be negative, got %v", c.AuthorScoreFloor)
	case c.SalienceExemptTopK < 0:
		return fmt.Errorf("recap: salience_exempt_top_k must not be negative, got %d", c.SalienceExemptTopK)
	case c.Buckets <= 0:
		return fmt.Errorf("recap: buckets must be positive, got %d", c.Buckets)
	case c.TokenBudget <= 0 || c.TokenBudget > HardRequestCeiling:
		return fmt.Errorf("recap: token_budget must be in (0,%d], got %d", HardRequestCeiling, c.TokenBudget)
	case c.AuthorFactReserveBytes < 0:
		return fmt.Errorf("recap: author_fact_reserve_bytes must not be negative, got %d", c.AuthorFactReserveBytes)
	case c.MinCandidates < MinCandidates:
		// The floor is a product decision, not a per-channel preference. A
		// channel may demand more before it will publish, never less.
		return fmt.Errorf("recap: min_candidates must be at least %d, got %d", MinCandidates, c.MinCandidates)
	case c.MinDistinctHandles < MinDistinctHandles:
		return fmt.Errorf("recap: min_distinct_handles must be at least %d, got %d", MinDistinctHandles, c.MinDistinctHandles)
	}
	return nil
}
