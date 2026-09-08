// Provenance verification. "Attribution is sacred" implemented as a gate rather
// than as a comment.
//
// Nothing the model returns is trusted here. An id is valid only if it names a
// line that was in the request we sent; the author must still not have opted
// out; the message must still exist and still say exactly what it said when we
// hashed it. Anything that fails is dropped and RECORDED, never repaired into
// something plausible.

package recap

import (
	"crypto/sha256"
	"fmt"
	"time"
)

// ConfabulationRatio is the share of returned ids that may fail verification
// before the whole recap is abandoned.
//
// Past this point the selection is not judgement over our candidate set — the
// model is producing ids that look like ids. When that is happening, the picks
// that happen to verify are not evidence of anything either, so none of it is
// published. One in ten is generous; it exists so that a single opt-out
// arriving mid-generation does not throw away a good recap.
const ConfabulationRatio = 0.10

// Provenance is one message as the database holds it RIGHT NOW, at hydration
// time. It is deliberately not the Candidate: the candidate is what we sent,
// this is what is true now, and the whole job here is comparing them.
type Provenance struct {
	MessageID    int64
	AuthorHandle string
	AuthorKey    string
	Text         string
	SentAt       time.Time
	Quotable     bool
}

// ProvenanceFunc reads a message back. It returns false when the message no
// longer exists, which is not an error — retention prunes, and a pruned message
// is simply no longer quotable.
type ProvenanceFunc func(messageID int64) (Provenance, bool, error)

// OptOutFunc reports whether an author key has opted out.
//
// Checked again HERE, at hydration time, even though prefilter S1 already
// removed opted-out authors. The set can change between the prefilter and the
// save — an opt-out that arrives while the model is thinking must be honoured,
// and honouring it means the request that arrived first does not win by
// accident. An error is fatal: if we cannot prove somebody has not opted out,
// we do not publish them.
type OptOutFunc func(authorKey string) (bool, error)

// RejectReason names why a selected id did not make it to the page. Closed set;
// an unclassified rejection would be a silent one.
type RejectReason string

const (
	RejectUnknownID      RejectReason = "unknown_id"
	RejectOptedOut       RejectReason = "opted_out"
	RejectMessageMissing RejectReason = "message_missing"
	RejectTextChanged    RejectReason = "text_changed"
	RejectNotQuotable    RejectReason = "not_quotable"
	RejectDuplicate      RejectReason = "duplicate_across_sections"
	RejectHostileRead    RejectReason = "hostile_read"
)

// Rejection is one selected id that did not survive, with the slot it was
// destined for. Logged, stored as a count on the recap, never rendered.
type Rejection struct {
	ID     string
	Slot   Slot
	Reason RejectReason
}

// SelectedQuote is one message that survived, bound to its provenance.
type SelectedQuote struct {
	ID        string
	Slot      Slot
	Rank      int
	Reason    PickReason
	Candidate Candidate
}

// SelectedTurn is the turn moment: two bucket indices and the quote that marks
// the eruption.
type SelectedTurn struct {
	QuietBucket int
	EruptBucket int
	Anchor      SelectedQuote
}

// Hydrated is a selection that has been proved against the database.
type Hydrated struct {
	MessageOfTheNight *SelectedQuote
	Wall              []SelectedQuote
	Peak              *SelectedQuote
	PeakKind          PeakKind
	Turn              *SelectedTurn

	// Excluded is the model's own exclusion list. OPS-ONLY, carried in memory
	// and never persisted: it counts against the confabulation ratio and vetoes
	// naming somebody whose every message was refused, and then it is dropped.
	// PROJECT.md §6.3 is explicit that she never sees what was filtered, and
	// ExclusionReason records why the reasons are not stored either.
	Excluded []ExcludedPick

	Rejections []Rejection
}

// Quotes returns every surviving quote in page order, ranked within its slot.
func (h Hydrated) Quotes() []SelectedQuote {
	var out []SelectedQuote
	if h.MessageOfTheNight != nil {
		out = append(out, *h.MessageOfTheNight)
	}
	out = append(out, h.Wall...)
	if h.Peak != nil {
		out = append(out, *h.Peak)
	}
	if h.Turn != nil {
		out = append(out, h.Turn.Anchor)
	}
	return out
}

// Hydrate turns a selection into quotes that can be proved.
//
// Order matters and is the order in the comments below: membership first
// because it is free and catches confabulation; opt-out next because it is the
// one check whose answer may have changed since the prefilter; provenance
// third; cross-section dedupe last, because it can only be judged once the
// survivors are known.
func Hydrate(sel Selection, sent map[string]Candidate, prov ProvenanceFunc, optedOut OptOutFunc) (Hydrated, error) {
	h := Hydrated{Excluded: sel.Excluded, PeakKind: sel.Peak.Kind}

	h.MessageOfTheNight, h.Rejections = bind(sel.MessageOfTheNight, SlotMessageOfTheNight, sent, h.Rejections)
	for _, q := range sel.Wall {
		var bound *SelectedQuote
		bound, h.Rejections = bind(q, SlotWall, sent, h.Rejections)
		if bound != nil {
			h.Wall = append(h.Wall, *bound)
		}
	}
	h.Peak, h.Rejections = bind(PickedQuote{ID: sel.Peak.AnchorID}, SlotPeak, sent, h.Rejections)
	if sel.Turn != nil {
		anchor, rejections := bind(PickedQuote{ID: sel.Turn.AnchorID}, SlotTurn, sent, h.Rejections)
		h.Rejections = rejections
		if anchor != nil {
			h.Turn = &SelectedTurn{
				QuietBucket: sel.Turn.QuietBucket,
				EruptBucket: sel.Turn.EruptBucket,
				Anchor:      *anchor,
			}
		}
	}

	// An id in the exclusion list that we never sent is confabulation too, and
	// it counts against the ratio even though nothing is rendered from it.
	for _, e := range sel.Excluded {
		if _, ok := sent[e.ID]; !ok {
			h.Rejections = append(h.Rejections, Rejection{ID: e.ID, Reason: RejectUnknownID})
		}
	}

	gated, err := gate(h, func(q SelectedQuote) (RejectReason, error) {
		out, err := optedOut(q.Candidate.AuthorKey)
		if err != nil {
			return "", fmt.Errorf("recap: checking the opt-out registry for %q: %w", q.Candidate.AuthorKey, err)
		}
		if out {
			return RejectOptedOut, nil
		}
		return "", nil
	})
	if err != nil {
		return Hydrated{}, err
	}

	gated, err = gate(gated, func(q SelectedQuote) (RejectReason, error) {
		return provenanceReason(q.Candidate, prov)
	})
	if err != nil {
		return Hydrated{}, err
	}

	gated = dedupeAcrossSections(gated)

	// The ratio is taken over every id the model returned, and it counts every
	// rejection, not only the confabulated ones. A recap where one quote in
	// five cannot be proved is not a recap worth publishing whoever's fault it
	// is; abandoning it costs one page, and the alternative failure mode is the
	// one CLAUDE.md calls product-destroying.
	returned := len(sel.ReturnedIDs())
	if returned > 0 && float64(len(gated.Rejections)) > ConfabulationRatio*float64(returned) {
		return Hydrated{}, fmt.Errorf("%w: %d of %d returned ids failed verification (%v)",
			ErrConfabulated, len(gated.Rejections), returned, reasonCounts(gated.Rejections))
	}
	if gated.MessageOfTheNight == nil {
		return Hydrated{}, fmt.Errorf("%w: nothing survived for the top of the page", ErrNothingSurvived)
	}
	return gated, nil
}

// bind resolves an id against the map of what was ACTUALLY SENT.
//
// This is the only place an id becomes a message, and it is a map lookup
// against the request, not a database query. That is what makes an invented id
// structurally unable to reach the page: it does not matter whether "c9999"
// happens to name a real message somewhere, because it was not in this request.
func bind(p PickedQuote, slot Slot, sent map[string]Candidate, rejections []Rejection) (*SelectedQuote, []Rejection) {
	c, ok := sent[p.ID]
	if !ok {
		return nil, append(rejections, Rejection{ID: p.ID, Slot: slot, Reason: RejectUnknownID})
	}
	return &SelectedQuote{ID: p.ID, Slot: slot, Reason: p.Reason, Candidate: c}, rejections
}

// provenanceReason proves one candidate against the message it claims to be.
func provenanceReason(c Candidate, prov ProvenanceFunc) (RejectReason, error) {
	m, ok, err := prov(c.MessageID)
	if err != nil {
		return "", fmt.Errorf("recap: reading message %d back: %w", c.MessageID, err)
	}
	if !ok {
		return RejectMessageMissing, nil
	}
	if !m.Quotable {
		return RejectNotQuotable, nil
	}
	// Hash, handle and send time together. Text alone would let an edit that
	// preserved the bytes but changed the attribution through.
	sum := sha256.Sum256([]byte(m.Text))
	if sum != c.TextSHA256 || m.Text != c.Text ||
		m.AuthorHandle != c.Handle || m.AuthorKey != c.AuthorKey ||
		!m.SentAt.Equal(c.SentAt) {
		return RejectTextChanged, nil
	}
	return "", nil
}

// gate applies one rejection rule to every slot, then repairs the page.
//
// REPAIR IS PROMOTION ONLY. When the message of the night is rejected, the
// first surviving wall entry that the same rule admits AT THE TOP moves up. We
// never substitute a candidate the model did not choose, however well it
// scored: raw relationship score is a ranking, not a judgement, and the whole
// reason there is a model in this pipeline is that the top-scored line is
// frequently not the best thing anyone said. A page that quietly promotes our
// own arithmetic into the spot the model declined to fill is a page making a
// claim nobody made.
//
// The promotion runs the rule again because the rule is slot-sensitive; see
// promoteAndRank.
func gate(h Hydrated, reject func(SelectedQuote) (RejectReason, error)) (Hydrated, error) {
	check := func(q *SelectedQuote) (bool, error) {
		if q == nil {
			return false, nil
		}
		reason, err := reject(*q)
		if err != nil {
			return false, err
		}
		if reason != "" {
			h.Rejections = append(h.Rejections, Rejection{ID: q.ID, Slot: q.Slot, Reason: reason})
			return false, nil
		}
		return true, nil
	}

	keep, err := check(h.MessageOfTheNight)
	if err != nil {
		return Hydrated{}, err
	}
	if !keep {
		h.MessageOfTheNight = nil
	}

	wall := h.Wall[:0:0]
	for i := range h.Wall {
		keep, err := check(&h.Wall[i])
		if err != nil {
			return Hydrated{}, err
		}
		if keep {
			wall = append(wall, h.Wall[i])
		}
	}
	h.Wall = wall

	keep, err = check(h.Peak)
	if err != nil {
		return Hydrated{}, err
	}
	if !keep {
		h.Peak = nil
	}

	if h.Turn != nil {
		keep, err := check(&h.Turn.Anchor)
		if err != nil {
			return Hydrated{}, err
		}
		if !keep {
			h.Turn = nil
		}
	}

	return promoteAndRank(h, reject)
}

// promoteAndRank fills an empty top slot from the wall and renumbers.
//
// Promotion is RE-JUDGED at the slot it is promoting into. Admit is
// slot-sensitive on purpose -- affectionate trash talk is admitted on the wall
// and nowhere else, because the top of the page is the one line rendered at
// 44px under her name -- so promoting on position alone would carry a message
// straight past the rule that let it onto the page in the first place. Each
// wall entry is offered to reject with Slot already rewritten; the first one
// that passes moves up and the rest stay exactly where they were admitted.
//
// A candidate refused for the top slot is NOT recorded as a rejection: it is
// still on the wall, still on the page, and Hydrate weighs rejections against
// the confabulation ratio. Counting a quote that is being rendered would push a
// good recap toward being abandoned.
//
// reject may be nil, which promotes the first wall entry unconditionally. That
// is what dedupeAcrossSections wants: it runs before the hostile read, so
// anything it promotes is still judged in its final slot afterwards.
func promoteAndRank(h Hydrated, reject func(SelectedQuote) (RejectReason, error)) (Hydrated, error) {
	if h.MessageOfTheNight == nil {
		for i := range h.Wall {
			promoted := h.Wall[i]
			promoted.Slot = SlotMessageOfTheNight
			if reject != nil {
				reason, err := reject(promoted)
				if err != nil {
					return Hydrated{}, err
				}
				if reason != "" {
					continue
				}
			}
			h.MessageOfTheNight = &promoted
			h.Wall = append(h.Wall[:i:i], h.Wall[i+1:]...)
			break
		}
	}
	if h.MessageOfTheNight != nil {
		h.MessageOfTheNight.Slot = SlotMessageOfTheNight
		h.MessageOfTheNight.Rank = 1
	}
	for i := range h.Wall {
		h.Wall[i].Slot = SlotWall
		h.Wall[i].Rank = i + 1
	}
	if h.Peak != nil {
		h.Peak.Slot = SlotPeak
		h.Peak.Rank = 1
	}
	if h.Turn != nil {
		h.Turn.Anchor.Slot = SlotTurn
		h.Turn.Anchor.Rank = 1
	}
	return h, nil
}

// dedupeAcrossSections keeps the first appearance of a message and drops the
// rest. First means highest on the page: message of the night, then the wall,
// then the peak, then the turn. One message quoted twice reads as a mistake and
// wastes a slot that could have carried somebody else.
func dedupeAcrossSections(h Hydrated) Hydrated {
	seen := map[int64]bool{}
	take := func(q *SelectedQuote) bool {
		if q == nil {
			return false
		}
		if seen[q.Candidate.MessageID] {
			h.Rejections = append(h.Rejections, Rejection{ID: q.ID, Slot: q.Slot, Reason: RejectDuplicate})
			return false
		}
		seen[q.Candidate.MessageID] = true
		return true
	}

	if !take(h.MessageOfTheNight) {
		h.MessageOfTheNight = nil
	}
	wall := h.Wall[:0:0]
	for i := range h.Wall {
		if take(&h.Wall[i]) {
			wall = append(wall, h.Wall[i])
		}
	}
	h.Wall = wall
	if !take(h.Peak) {
		h.Peak = nil
	}
	if h.Turn != nil && !take(&h.Turn.Anchor) {
		h.Turn = nil
	}
	// nil predicate: this runs before the hostile read, so whatever is promoted
	// here is still judged in its final slot by ApplyHostileRead.
	out, _ := promoteAndRank(h, nil)
	return out
}

// ApplyHostileRead drops everything the verdict and the standing do not admit.
//
// It runs the same gate as provenance does, so a message of the night refused
// by the hostile read is repaired by promotion in exactly the same way, and a
// missing verdict is a refusal rather than a pass.
//
// Admit is slot-sensitive, and gate re-asks it with the promoted quote's Slot
// already rewritten. That is what stops a wall-only verdict -- affectionate
// trash talk -- being carried to the top of the page by a promotion.
func ApplyHostileRead(h Hydrated, verdicts map[string]Verdict, signals map[string]Signals, tier CorpusTier) (Hydrated, error) {
	return gate(h, func(q SelectedQuote) (RejectReason, error) {
		v, ok := verdicts[q.ID]
		if !ok {
			return RejectHostileRead, nil
		}
		if Admit(v, signals[q.Candidate.AuthorKey], q.Slot, tier) {
			return "", nil
		}
		return RejectHostileRead, nil
	})
}

func reasonCounts(rs []Rejection) map[RejectReason]int {
	out := map[RejectReason]int{}
	for _, r := range rs {
		out[r.Reason]++
	}
	return out
}
