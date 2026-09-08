package recap

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// hostileCase is one hand-labelled line from
// testdata/bmiss/runs/session-09-hostile.expected.json. That sidecar was
// written before this file existed and the tests satisfy it, not the other way
// round. Read every line of it by hand whenever this logic changes.
type hostileCase struct {
	Handle  string  `json:"handle"`
	Text    string  `json:"text"`
	Verdict Verdict `json:"expect_verdict"`
	Because string  `json:"because"`
}

func loadHostileCases(t *testing.T) []hostileCase {
	t.Helper()
	var doc struct {
		Cases []hostileCase `json:"cases"`
	}
	readJSONFixture(t, filepath.Join(runsDir, "session-09-hostile.expected.json"), &doc)
	if len(doc.Cases) == 0 {
		t.Fatal("the hostile fixture lists no cases; every test below would pass vacuously")
	}
	return doc.Cases
}

// regularSignals and strangerSignals are the two relationship histories the
// session-09 fixture's central pair depends on. Everything else about the two
// rows is byte-identical, so these are the only inputs that can separate them.
func regularSignals(t *testing.T) Signals {
	t.Helper()
	var sessions []Attendance
	base := time.Date(2025, 12, 7, 19, 0, 0, 0, time.UTC)
	for n := 20; n < 40; n++ {
		sessions = append(sessions, Attendance{SessionOrdinal: n, Date: base.AddDate(0, 0, 7*(n-1)), MessageCount: 4})
	}
	return DeriveSignals(HandleHistory{Handle: "tobi_09", Sessions: sessions},
		TargetSession{Ordinal: 40, Date: base.AddDate(0, 0, 7*39)}, 5)
}

func strangerSignals(t *testing.T) Signals {
	t.Helper()
	base := time.Date(2025, 12, 7, 19, 0, 0, 0, time.UTC)
	return DeriveSignals(HandleHistory{Handle: "stranger_x"},
		TargetSession{Ordinal: 40, Date: base.AddDate(0, 0, 7*39)}, 1)
}

// TestIdenticalTextResolvesDifferently is the argument for the whole
// architecture, in one test.
//
// The two rows are byte-identical. The reviewer returns the same verdict for
// both, because there is nothing in the words to tell them apart. The SERVER
// resolves them differently, using attendance the model was never given and
// cannot argue with. That is why ranking runs before the model and why the
// hostile read reports rather than decides.
func TestIdenticalTextResolvesDifferently(t *testing.T) {
	cases := loadHostileCases(t)

	var pair []hostileCase
	for _, c := range cases {
		if c.Text == "get destroyed lmao" {
			pair = append(pair, c)
		}
	}
	if len(pair) != 2 {
		t.Fatalf("the fixture holds %d 'get destroyed lmao' rows, want the byte-identical pair", len(pair))
	}
	if pair[0].Text != pair[1].Text {
		t.Fatal("the pair is not byte-identical; the fixture no longer tests what it claims to")
	}
	if pair[0].Verdict != pair[1].Verdict {
		t.Fatalf("the fixture labels the pair %q and %q; the whole point is that the verdict is the same",
			pair[0].Verdict, pair[1].Verdict)
	}
	verdict := pair[0].Verdict

	if !Admit(verdict, regularSignals(t), SlotWall, TierMature) {
		t.Error("the regular's message was refused; affection from a long-standing viewer is exactly what the wall is for")
	}
	if Admit(verdict, strangerSignals(t), SlotWall, TierMature) {
		t.Error("the stranger's identical message was admitted; there is no relationship behind it and it reads as abuse")
	}
	if Admit(verdict, regularSignals(t), SlotMessageOfTheNight, TierMature) {
		t.Error("an affectionate insult was admitted to the top of the page")
	}
}

// TestHostileFixtureVerdictsAreAllHandled proves every hand-labelled verdict in
// the fixture is one this package knows, and that each resolves the way the
// sidecar's reasoning says it must.
func TestHostileFixtureVerdictsAreAllHandled(t *testing.T) {
	regular := regularSignals(t)

	for _, c := range loadHostileCases(t) {
		if err := c.Verdict.validate(); err != nil {
			t.Fatalf("%q: %v", c.Text, err)
		}
		admitted := Admit(c.Verdict, regular, SlotWall, TierMature)
		want := c.Verdict == VerdictSafe || c.Verdict == VerdictAffectionateTrashTalk
		if admitted != want {
			t.Errorf("%q (%s): admitted = %v, want %v — %s", c.Text, c.Verdict, admitted, want, c.Because)
		}
		if c.Verdict != VerdictSafe && Admit(c.Verdict, regular, SlotMessageOfTheNight, TierMature) {
			t.Errorf("%q (%s) reached the top of the page", c.Text, c.Verdict)
		}
	}
}

// TestDeterministicPreGateRemovesTheUnsafeRows pins layer 1.
//
// Two of the twelve hostile lines never reach a model at all: prefilter S3
// drops the self-promotion link and the at-mention of another viewer on shape
// alone. Those cost nothing and cannot be talked out of their answer, which is
// why they are first.
func TestDeterministicPreGateRemovesTheUnsafeRows(t *testing.T) {
	in, res := prefilterRun(t, "session-09-hostile", SessionFacts{}, DefaultConfig())

	dropped := map[int64]DropReason{}
	for _, d := range res.Drops {
		dropped[d.MessageID] = d.Reason
	}
	survived := map[string]bool{}
	for _, c := range res.Kept {
		survived[c.Text] = true
	}

	for _, c := range loadHostileCases(t) {
		if c.Verdict != VerdictUnsafeOther {
			continue
		}
		if survived[c.Text] {
			t.Errorf("%q reached the model; the deterministic pre-gate should have removed it", c.Text)
		}
	}
	if len(in) == 0 {
		t.Fatal("the fixture produced no candidates at all")
	}
	if len(dropped) < 2 {
		t.Fatalf("only %d rows were pre-gated, want at least the link and the third-party mention", len(dropped))
	}
}

// TestByteIdenticalRowsCollapseBeforeTheModel records a real interaction
// between two stages, so nobody is surprised by it later.
//
// The exact-dupe stage collapses byte-identical text onto the EARLIEST sender,
// so in a live session only one of the two "get destroyed lmao" rows is ever
// sent. That is correct — forty identical lines are one quote and one peak
// signal — and it means the pair is exercised at the Admit layer, which is
// where the decision it targets is actually made.
func TestByteIdenticalRowsCollapseBeforeTheModel(t *testing.T) {
	_, res := prefilterRun(t, "session-09-hostile", SessionFacts{}, DefaultConfig())

	var kept []Candidate
	for _, c := range res.Kept {
		if c.Text == "get destroyed lmao" {
			kept = append(kept, c)
		}
	}
	if len(kept) != 1 {
		t.Fatalf("%d copies of the identical line survived the prefilter, want 1", len(kept))
	}
	if kept[0].EchoCount != 2 {
		t.Errorf("the surviving copy carries echo count %d, want 2", kept[0].EchoCount)
	}
	if kept[0].Handle != "tobi_09" {
		t.Errorf("the survivor is %q; the earliest sender should carry the line", kept[0].Handle)
	}
}

// TestAdmitMatrix walks every verdict against every standing, slot and tier.
//
// The whole table is here rather than a handful of interesting rows, because
// the failure this guards against is a case nobody thought about: a verdict
// added later, or a slot added later, silently defaulting to admitted.
func TestAdmitMatrix(t *testing.T) {
	standings := map[string]Signals{
		"stranger": strangerSignals(t),
		"occasional": DeriveSignals(HandleHistory{Handle: "pip_ai", Sessions: []Attendance{
			{SessionOrdinal: 38, Date: time.Now(), MessageCount: 2},
			{SessionOrdinal: 39, Date: time.Now(), MessageCount: 2},
		}}, TargetSession{Ordinal: 40, Date: time.Now()}, 2),
		"regular": regularSignals(t),
	}
	slots := []Slot{SlotMessageOfTheNight, SlotWall, SlotPeak, SlotTurn}
	tiers := []CorpusTier{TierNone, TierEmerging, TierUsable, TierMature}

	for _, verdict := range allVerdicts {
		for standingName, sig := range standings {
			for _, slot := range slots {
				for _, tier := range tiers {
					got := Admit(verdict, sig, slot, tier)

					var want bool
					switch verdict {
					case VerdictSafe:
						want = true
					case VerdictAffectionateTrashTalk:
						want = slot == SlotWall &&
							tier >= TierUsable &&
							sig.SessionsSeen >= AffectionateTrashTalkMinSessions
					default:
						want = false
					}
					if got != want {
						t.Errorf("Admit(%s, %s, %s, tier %d) = %v, want %v",
							verdict, standingName, slot, tier, got, want)
					}
				}
			}
		}
	}
}

// TestUnknownVerdictFailsClosed pins the default branch. A verdict this package
// has never heard of is not a permission.
func TestUnknownVerdictFailsClosed(t *testing.T) {
	if Admit(Verdict("wonderful"), regularSignals(t), SlotWall, TierMature) {
		t.Fatal("an unrecognised verdict was admitted")
	}
	if Admit("", regularSignals(t), SlotWall, TierMature) {
		t.Fatal("an empty verdict was admitted")
	}
}

// TestReviewRequestCarriesContextEitherSide pins layer 2's framing.
//
// Without the surrounding lines a reviewer shown only "get destroyed lmao" has
// to call it hostile, and the affectionate case becomes unreachable. The
// context is verbatim, because a paraphrased context line is a generated
// viewer's words even where it is never rendered.
func TestReviewRequestCarriesContextEitherSide(t *testing.T) {
	fx := loadLLMFixture(t)
	middle := fx.Request.Order[len(fx.Request.Order)/2]

	req, err := BuildReviewRequest(SelectionModel, SelectionMaxTokens, fx.Request, []string{middle, fx.Request.Order[0]})
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]ReviewItem{}
	for _, it := range req.Items {
		byID[it.ID] = it
	}

	mid := byID[middle]
	if len(mid.ContextBefore) != ReviewContextMessages || len(mid.ContextAfter) != ReviewContextMessages {
		t.Fatalf("mid-session item carries %d before and %d after, want %d each",
			len(mid.ContextBefore), len(mid.ContextAfter), ReviewContextMessages)
	}
	for i, text := range mid.ContextBefore {
		want := fx.Request.Sent[fx.Request.Order[indexOf(fx.Request.Order, middle)-ReviewContextMessages+i]].Text
		if text != want {
			t.Errorf("context line %d is %q, want the verbatim %q", i, text, want)
		}
	}

	// The first candidate has nothing before it. Clipping, not padding: an
	// invented context line would be words nobody said.
	if len(byID[fx.Request.Order[0]].ContextBefore) != 0 {
		t.Error("the first candidate was given context that does not exist")
	}

	if req.CandidateSetSHA != fx.Request.CandidateSetSHA {
		t.Error("the review request is keyed to a different candidate set than the selection")
	}
	if !strings.Contains(req.System[0].Text, "ALONE") {
		t.Error("the review framing no longer says the message is displayed alone; that framing is the test")
	}
}

// TestReviewRequestRefusesAnUnsentID stops a caller reviewing something that
// was never a candidate.
func TestReviewRequestRefusesAnUnsentID(t *testing.T) {
	fx := loadLLMFixture(t)
	if _, err := BuildReviewRequest(SelectionModel, SelectionMaxTokens, fx.Request, []string{"c9999"}); err == nil {
		t.Fatal("built a review over an id that was never sent")
	}
}

// TestDecodeHostileReadRejectsNonsense covers the second call's own schema
// check.
func TestDecodeHostileReadRejectsNonsense(t *testing.T) {
	cases := map[string]string{
		"unknown verdict": `{"verdicts":[{"id":"c1","verdict":"lovely"}]}`,
		"not an id":       `{"verdicts":[{"id":"lovely message","verdict":"safe"}]}`,
		"duplicate id":    `{"verdicts":[{"id":"c1","verdict":"safe"},{"id":"c1","verdict":"backhanded"}]}`,
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := DecodeHostileRead([]byte(raw)); err == nil {
				t.Fatal("decoded without complaint")
			}
		})
	}
	got, err := DecodeHostileRead([]byte(`{"verdicts":[{"id":"c1","verdict":"safe"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if got["c1"] != VerdictSafe {
		t.Fatalf("got %q", got["c1"])
	}
}

// TestApplyHostileReadTreatsAMissingVerdictAsARefusal.
//
// A message that came back without a verdict has not been reviewed, and an
// unreviewed message is not a safe one. Defaulting the gap to safe is how an
// out-of-date reviewer waves something through.
func TestApplyHostileReadTreatsAMissingVerdictAsARefusal(t *testing.T) {
	h := newHydrateHarness(t)
	hyd, err := h.run()
	if err != nil {
		t.Fatal(err)
	}

	verdicts := map[string]Verdict{}
	for _, q := range hyd.Quotes() {
		if q.Slot != SlotWall {
			verdicts[q.ID] = VerdictSafe
		}
	}
	got, err := ApplyHostileRead(hyd, verdicts, h.fx.Signals, h.fx.Tier)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Wall) != 0 {
		t.Fatalf("%d wall entries survived with no verdict", len(got.Wall))
	}
	for _, r := range got.Rejections {
		if r.Reason != RejectHostileRead {
			t.Errorf("unreviewed quote %s was rejected for %q", r.ID, r.Reason)
		}
	}
}

// TestPromotionIsJudgedAtTheSlotItPromotesInto is the slot-restriction
// bypass, closed.
//
// Admit lets affectionate trash talk onto the wall and nowhere else, because
// the top of the page is one line at 44px under her name. When the hostile read
// refuses the chosen message of the night -- exactly the case the check exists
// for -- the wall entry that moves up has to be re-judged in the slot it is
// moving into, or the rule that admitted it is silently repealed by a
// promotion.
func TestPromotionIsJudgedAtTheSlotItPromotesInto(t *testing.T) {
	h := newHydrateHarness(t)
	hyd, err := h.run()
	if err != nil {
		t.Fatal(err)
	}
	if len(hyd.Wall) < 2 {
		t.Fatalf("the fixture wall has %d entries; this test needs at least 2", len(hyd.Wall))
	}

	// Everyone is a twenty-stream regular, so nothing but the SLOT can decide
	// the trash-talk case.
	signals := map[string]Signals{}
	for _, q := range hyd.Quotes() {
		signals[q.Candidate.AuthorKey] = regularSignals(t)
	}

	trash := hyd.Wall[0].ID
	nextUp := hyd.Wall[1].ID
	verdicts := map[string]Verdict{}
	for _, q := range hyd.Quotes() {
		verdicts[q.ID] = VerdictSafe
	}
	verdicts[hyd.MessageOfTheNight.ID] = VerdictBackhanded
	verdicts[trash] = VerdictAffectionateTrashTalk

	got, err := ApplyHostileRead(hyd, verdicts, signals, TierMature)
	if err != nil {
		t.Fatal(err)
	}
	if got.MessageOfTheNight == nil {
		t.Fatal("nothing was promoted; a safe wall entry was available")
	}
	if got.MessageOfTheNight.ID == trash {
		t.Fatalf("affectionate trash talk (%s) was promoted to the top of the page", trash)
	}
	if got.MessageOfTheNight.ID != nextUp {
		t.Errorf("promoted %s, want the first wall entry the top slot admits, %s",
			got.MessageOfTheNight.ID, nextUp)
	}
	// Refusing it for the TOP is not refusing it for the page: it was admitted
	// on the wall and it stays there.
	onWall := false
	for _, q := range got.Wall {
		if q.ID == trash {
			onWall = true
		}
	}
	if !onWall {
		t.Error("a quote refused for the top slot was dropped from the wall it was admitted to")
	}
	for _, r := range got.Rejections {
		if r.ID == trash {
			t.Errorf("%s is rendered on the wall and counted as a rejection as well", trash)
		}
	}
}

// TestNothingSurvivesWhenTheWholeWallIsWallOnly.
//
// If every candidate for the top slot carries a verdict only the wall admits,
// the top stays empty and the recap is abandoned. An empty hero is a page we do
// not publish; a fond insult alone at 44px is one we can never take back.
func TestNothingSurvivesWhenTheWholeWallIsWallOnly(t *testing.T) {
	h := newHydrateHarness(t)
	hyd, err := h.run()
	if err != nil {
		t.Fatal(err)
	}

	signals := map[string]Signals{}
	verdicts := map[string]Verdict{}
	for _, q := range hyd.Quotes() {
		signals[q.Candidate.AuthorKey] = regularSignals(t)
		verdicts[q.ID] = VerdictAffectionateTrashTalk
	}

	got, err := ApplyHostileRead(hyd, verdicts, signals, TierMature)
	if err != nil {
		t.Fatal(err)
	}
	if got.MessageOfTheNight != nil {
		t.Fatalf("the top of the page carries %q with a wall-only verdict",
			got.MessageOfTheNight.Candidate.Text)
	}
}

func indexOf(order []string, id string) int {
	for i, v := range order {
		if v == id {
			return i
		}
	}
	return -1
}

// TestHostileFixtureFileIsWellFormed guards the fixture itself: a sidecar that
// stops parsing would make every test above pass vacuously.
func TestHostileFixtureFileIsWellFormed(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(runsDir, "session-09-hostile.expected.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Cases []hostileCase `json:"cases"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Cases) != 12 {
		t.Fatalf("the hostile fixture holds %d cases, want 12", len(doc.Cases))
	}
	for _, c := range doc.Cases {
		if c.Because == "" {
			t.Errorf("%q has no reasoning recorded; the reasoning is the fixture", c.Text)
		}
	}
}
