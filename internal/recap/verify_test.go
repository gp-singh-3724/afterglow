package recap

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"testing"
	"time"
)

// hydrateHarness is a selection over the fixture session plus the two lookups
// Hydrate needs. The lookups default to "everything is exactly as we sent it",
// so each test changes one fact and nothing else.
type hydrateHarness struct {
	fx          *llmFixture
	selection   Selection
	missing     map[int64]bool
	optedOut    map[string]bool
	changed     map[int64]string
	notQuotable map[int64]bool
	reads       []int64
}

func newHydrateHarness(t *testing.T) *hydrateHarness {
	t.Helper()
	fx := loadLLMFixture(t)
	sel, _, err := NewFixtureSelector(llmDir).Select(t.Context(), fx.Request)
	if err != nil {
		t.Fatalf("loading the recorded selection: %v", err)
	}
	return &hydrateHarness{
		fx:          fx,
		selection:   sel,
		missing:     map[int64]bool{},
		optedOut:    map[string]bool{},
		changed:     map[int64]string{},
		notQuotable: map[int64]bool{},
	}
}

func (h *hydrateHarness) prov() ProvenanceFunc {
	return func(id int64) (Provenance, bool, error) {
		if h.missing[id] {
			return Provenance{}, false, nil
		}
		for _, m := range h.fx.Messages {
			if m.ID != id {
				continue
			}
			text := m.Text
			if replacement, ok := h.changed[id]; ok {
				text = replacement
			}
			return Provenance{
				MessageID:    m.ID,
				AuthorHandle: m.AuthorHandle,
				AuthorKey:    m.AuthorKey,
				Text:         text,
				SentAt:       m.SentAt,
				Quotable:     m.Quotable() && !h.notQuotable[id],
			}, true, nil
		}
		return Provenance{}, false, nil
	}
}

func (h *hydrateHarness) optOut() OptOutFunc {
	return func(key string) (bool, error) { return h.optedOut[key], nil }
}

func (h *hydrateHarness) run() (Hydrated, error) {
	return Hydrate(h.selection, h.fx.Request.Sent, h.prov(), h.optOut())
}

// TestHydrateAcceptsAnHonestSelection is the baseline the rejection tests move
// away from. Without it a rejection test could be passing because everything is
// rejected.
func TestHydrateAcceptsAnHonestSelection(t *testing.T) {
	h := newHydrateHarness(t)
	got, err := h.run()
	if err != nil {
		t.Fatalf("hydrating a clean selection: %v", err)
	}
	if len(got.Rejections) != 0 {
		t.Fatalf("clean selection produced rejections: %v", got.Rejections)
	}
	if got.MessageOfTheNight == nil || got.Peak == nil || got.Turn == nil {
		t.Fatal("a clean selection lost a section")
	}
	if len(got.Wall) != len(h.selection.Wall) {
		t.Fatalf("wall has %d entries, want %d", len(got.Wall), len(h.selection.Wall))
	}
	// Ranks are dense and 1-based, because recap_quotes is UNIQUE on
	// (recap_id, slot, rank) and a gap would be a hole in the page.
	for i, q := range got.Wall {
		if q.Rank != i+1 {
			t.Errorf("wall entry %d has rank %d", i, q.Rank)
		}
	}
}

// TestHydrateRejectsAnUnknownID is the confabulation case: an id that looks
// exactly like an id and names nothing we sent.
//
// Membership is checked against the request, not against the database. It does
// not matter whether some message somewhere happens to be numbered that way —
// it was not in this request, so it cannot be in this recap.
func TestHydrateRejectsAnUnknownID(t *testing.T) {
	h := newHydrateHarness(t)
	h.selection.Wall[0].ID = "c9999"

	got, err := h.run()
	if err != nil {
		t.Fatalf("one bad id out of %d should not sink the recap: %v", len(h.selection.ReturnedIDs()), err)
	}
	assertRejected(t, got, "c9999", RejectUnknownID)

	for _, q := range got.Quotes() {
		if q.ID == "c9999" {
			t.Fatal("an invented id reached the page")
		}
	}
	// Nothing was looked up for it: an id we never sent is refused before any
	// database work happens.
	for _, q := range got.Quotes() {
		if q.Candidate.MessageID == 0 {
			t.Fatal("a quote was bound to no message")
		}
	}
}

// TestHydrateRejectsAnOptedOutAuthorEvenThoughThePrefilterAlreadyChecked.
//
// The registry is consulted AGAIN here because the set can change between the
// prefilter and the save. Someone who asks not to be quoted while the model is
// thinking must be honoured; the request that arrived first does not win.
func TestHydrateRejectsAnOptedOutAuthor(t *testing.T) {
	h := newHydrateHarness(t)
	victim := h.fx.Request.Sent[h.selection.Wall[0].ID]
	h.optedOut[victim.AuthorKey] = true

	got, err := h.run()
	if err != nil {
		t.Fatalf("hydrating: %v", err)
	}
	assertRejected(t, got, h.selection.Wall[0].ID, RejectOptedOut)
	for _, q := range got.Quotes() {
		if q.Candidate.AuthorKey == victim.AuthorKey {
			t.Fatalf("%q opted out and is still on the page", victim.AuthorKey)
		}
	}
}

// TestHydrateRejectsAChangedMessage covers the provenance snapshot going stale:
// the row still exists and no longer says what we hashed.
func TestHydrateRejectsAChangedMessage(t *testing.T) {
	h := newHydrateHarness(t)
	target := h.fx.Request.Sent[h.selection.Wall[1].ID]
	h.changed[target.MessageID] = target.Text + " (edited)"

	got, err := h.run()
	if err != nil {
		t.Fatalf("hydrating: %v", err)
	}
	assertRejected(t, got, h.selection.Wall[1].ID, RejectTextChanged)
	for _, q := range got.Quotes() {
		if q.Candidate.MessageID == target.MessageID {
			t.Fatal("a message whose text changed is still quoted")
		}
	}
}

// TestHydrateRejectsAMissingMessage covers retention having pruned the row.
func TestHydrateRejectsAMissingMessage(t *testing.T) {
	h := newHydrateHarness(t)
	target := h.fx.Request.Sent[h.selection.Wall[2].ID]
	h.missing[target.MessageID] = true

	got, err := h.run()
	if err != nil {
		t.Fatalf("hydrating: %v", err)
	}
	assertRejected(t, got, h.selection.Wall[2].ID, RejectMessageMissing)
}

// TestHydrateRejectsAMessageThatIsNoLongerQuotable covers the row being
// re-ingested as truncated or as an app-authored description.
func TestHydrateRejectsAMessageThatIsNoLongerQuotable(t *testing.T) {
	h := newHydrateHarness(t)
	target := h.fx.Request.Sent[h.selection.Wall[3].ID]
	h.notQuotable[target.MessageID] = true

	got, err := h.run()
	if err != nil {
		t.Fatalf("hydrating: %v", err)
	}
	assertRejected(t, got, h.selection.Wall[3].ID, RejectNotQuotable)
}

// TestHydratePromotesRatherThanSubstitutes is the repair rule.
//
// When the message of the night is rejected, the first surviving wall entry
// moves up. Nothing else may fill that slot — least of all our own top-scored
// candidate, because raw relationship score is a ranking and the whole reason
// there is a model in this pipeline is that the top-ranked line is frequently
// not the best thing anybody said.
func TestHydratePromotesRatherThanSubstitutes(t *testing.T) {
	h := newHydrateHarness(t)
	original := h.selection.MessageOfTheNight.ID
	promoted := h.selection.Wall[0].ID
	h.optedOut[h.fx.Request.Sent[original].AuthorKey] = true

	got, err := h.run()
	if err != nil {
		t.Fatalf("hydrating: %v", err)
	}
	if got.MessageOfTheNight == nil {
		t.Fatal("nothing was promoted")
	}
	if got.MessageOfTheNight.ID != promoted {
		t.Fatalf("promoted %s, want the first wall entry %s", got.MessageOfTheNight.ID, promoted)
	}
	if got.MessageOfTheNight.Slot != SlotMessageOfTheNight {
		t.Error("the promoted quote kept its old slot")
	}
	for _, q := range got.Wall {
		if q.ID == promoted {
			t.Fatal("the promoted quote is still on the wall as well")
		}
	}
	// And nothing that was not chosen appeared.
	chosen := map[string]bool{h.selection.MessageOfTheNight.ID: true}
	for _, q := range h.selection.Wall {
		chosen[q.ID] = true
	}
	chosen[h.selection.Peak.AnchorID] = true
	chosen[h.selection.Turn.AnchorID] = true
	for _, q := range got.Quotes() {
		if !chosen[q.ID] {
			t.Fatalf("%s reached the page and the model never chose it", q.ID)
		}
	}
}

// TestHydrateDedupesAcrossSections keeps one message from being quoted twice.
func TestHydrateDedupesAcrossSections(t *testing.T) {
	h := newHydrateHarness(t)
	h.selection.Peak.AnchorID = h.selection.MessageOfTheNight.ID

	got, err := h.run()
	if err != nil {
		t.Fatalf("hydrating: %v", err)
	}
	if got.Peak != nil {
		t.Fatal("the peak repeated the message of the night")
	}
	assertRejected(t, got, h.selection.MessageOfTheNight.ID, RejectDuplicate)
	if got.MessageOfTheNight == nil {
		t.Fatal("dedupe dropped the higher slot instead of the lower one")
	}
}

// TestHydrateAbandonsAConfabulatingSelection is the whole-recap failure.
//
// Past the threshold the selection is not judgement over our candidates — the
// model is producing things shaped like ids. When that is happening the picks
// that happen to verify are not evidence of anything either, so nothing is
// published and NOTHING IS STORED.
func TestHydrateAbandonsAConfabulatingSelection(t *testing.T) {
	h := newHydrateHarness(t)
	for i := range h.selection.Wall {
		h.selection.Wall[i].ID = fmt.Sprintf("c%d", 9000+i)
	}

	got, err := h.run()
	if !errors.Is(err, ErrConfabulated) {
		t.Fatalf("hydrated a confabulating selection: err = %v", err)
	}
	if len(got.Quotes()) != 0 {
		t.Fatal("a failed hydration still produced quotes; a failure must leave no trace")
	}
	if got.MessageOfTheNight != nil || got.Peak != nil || got.Turn != nil {
		t.Fatal("a failed hydration returned a partly built recap")
	}
}

// TestHydrateFailsWhenNothingIsLeftForTheTop pins that a page cannot exist
// without its top quote. A wall under an empty heading is not a degraded recap,
// it is a broken one.
func TestHydrateFailsWhenNothingIsLeftForTheTop(t *testing.T) {
	h := newHydrateHarness(t)
	for _, id := range append([]string{h.selection.MessageOfTheNight.ID}, wallIDs(h.selection)...) {
		h.optedOut[h.fx.Request.Sent[id].AuthorKey] = true
	}

	if _, err := h.run(); !errors.Is(err, ErrNothingSurvived) && !errors.Is(err, ErrConfabulated) {
		t.Fatalf("published a recap with no top quote: err = %v", err)
	}
}

// TestProvenanceComparesMoreThanTheText proves the hash is not the only gate: a
// message re-attributed to somebody else, or re-timed, is refused even though
// its bytes are identical.
func TestProvenanceComparesMoreThanTheText(t *testing.T) {
	text := "you sounded so much happier tonight"
	sum := sha256.Sum256([]byte(text))
	sent := time.Date(2026, 9, 6, 20, 0, 0, 0, time.UTC)
	c := Candidate{MessageID: 7, Handle: "dee_", AuthorKey: "dee", Text: text, SentAt: sent, TextSHA256: sum}

	cases := []struct {
		name string
		now  Provenance
		want RejectReason
	}{
		{"unchanged", Provenance{MessageID: 7, AuthorHandle: "dee_", AuthorKey: "dee", Text: text, SentAt: sent, Quotable: true}, ""},
		{"reattributed", Provenance{MessageID: 7, AuthorHandle: "someone_else", AuthorKey: "someone_else", Text: text, SentAt: sent, Quotable: true}, RejectTextChanged},
		{"retimed", Provenance{MessageID: 7, AuthorHandle: "dee_", AuthorKey: "dee", Text: text, SentAt: sent.Add(time.Hour), Quotable: true}, RejectTextChanged},
		{"no longer quotable", Provenance{MessageID: 7, AuthorHandle: "dee_", AuthorKey: "dee", Text: text, SentAt: sent, Quotable: false}, RejectNotQuotable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := provenanceReason(c, func(int64) (Provenance, bool, error) { return tc.now, true, nil })
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func assertRejected(t *testing.T, h Hydrated, id string, reason RejectReason) {
	t.Helper()
	for _, r := range h.Rejections {
		if r.ID == id && r.Reason == reason {
			return
		}
	}
	t.Fatalf("no rejection of %s for %q; got %v", id, reason, h.Rejections)
}

func wallIDs(s Selection) []string {
	out := make([]string, 0, len(s.Wall))
	for _, q := range s.Wall {
		out = append(out, q.ID)
	}
	return out
}
