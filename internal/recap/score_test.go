package recap

import (
	"encoding/json"
	"flag"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// updateGolden rewrites the golden ranking instead of asserting against it.
// The golden depends on DefaultWeights, so unlike msgkey_golden.json no
// producer outside Go can emit it; a flag is the boring way to regenerate one.
//
//	go test ./internal/recap -run Golden -update
var updateGolden = flag.Bool("update", false, "rewrite testdata golden files from the current output")

const goldenRankingPath = historyDir + "/expected_ranking.json"

type goldenRankings struct {
	Note     string          `json:"note"`
	Rankings []goldenRanking `json:"rankings"`
}

type goldenRanking struct {
	TargetSession int                `json:"target_session"`
	PriorSessions int                `json:"prior_sessions"`
	Ranking       []goldenRankingRow `json:"ranking"`
}

type goldenRankingRow struct {
	Rank         int     `json:"rank"`
	Handle       string  `json:"handle"`
	Score        float64 `json:"score"`
	SessionsSeen int     `json:"sessions_seen"`
	MessagesThis int     `json:"messages_this"`
	Standing     string  `json:"standing"`
}

// TestGoldenRanking is the reviewable diff. A change to any number in
// DefaultWeights shows up here as a list of who moved and by how much, which is
// the only honest way to review a ranking change.
func TestGoldenRanking(t *testing.T) {
	c := loadHistoryCorpus(t)

	got := goldenRankings{
		Note: "Sessions 45 and 50 of testdata/bmiss/history, scored with recap.DefaultWeights(). " +
			"Scores are rounded to 4 decimals for a readable diff; the ordering is what matters. " +
			"ghost is absent because ghost is opted out; dev_null is absent because it has " +
			"never said anything quotable, however many streams it has turned up to. " +
			"Session 45 is here for mira, who comes back that night after 32 streams away.",
	}
	// 45 is mira's return, 50 is newvoice's first word and kai's 47 of 50.
	for _, target := range []int{45, 50} {
		prior := c.target(target).PriorSessions()
		tier := TierFor(prior)
		block := goldenRanking{TargetSession: target, PriorSessions: prior}

		for i, a := range RankAuthors(c.signalsFor(target, false), prior, DefaultWeights()) {
			block.Ranking = append(block.Ranking, goldenRankingRow{
				Rank:         i + 1,
				Handle:       a.Handle,
				Score:        round4(a.Score),
				SessionsSeen: a.Signals.SessionsSeen,
				MessagesThis: a.Signals.MessagesThis,
				Standing:     StandingText(BadgeFor(a.Signals, tier)),
			})
		}
		got.Rankings = append(got.Rankings, block)
	}

	if *updateGolden {
		raw, err := json.MarshalIndent(got, "", "  ")
		if err != nil {
			t.Fatalf("encoding golden ranking: %v", err)
		}
		if err := os.WriteFile(filepath.Clean(goldenRankingPath), append(raw, '\n'), 0o644); err != nil {
			t.Fatalf("writing golden ranking: %v", err)
		}
		t.Logf("rewrote %s", goldenRankingPath)
		return
	}

	var want goldenRankings
	readJSONFixture(t, goldenRankingPath, &want)

	if len(got.Rankings) != len(want.Rankings) {
		t.Fatalf("produced %d rankings, golden has %d", len(got.Rankings), len(want.Rankings))
	}
	for b := range want.Rankings {
		g, w := got.Rankings[b], want.Rankings[b]
		if g.TargetSession != w.TargetSession || g.PriorSessions != w.PriorSessions {
			t.Fatalf("block %d: session %d/%d prior, golden says %d/%d",
				b, g.TargetSession, g.PriorSessions, w.TargetSession, w.PriorSessions)
		}
		if len(g.Ranking) != len(w.Ranking) {
			t.Fatalf("session %d: ranked %d handles, golden has %d", w.TargetSession, len(g.Ranking), len(w.Ranking))
		}
		for i := range w.Ranking {
			if g.Ranking[i] != w.Ranking[i] {
				t.Errorf("session %d rank %d:\n got %+v\nwant %+v", w.TargetSession, i+1, g.Ranking[i], w.Ranking[i])
			}
		}
	}
}

// TestScoringIgnoresTheFuture is the no-future-leak property at the score
// level: a recap regenerated after twenty more streams have been captured must
// come out byte-identical to the one that was sent on the night.
func TestScoringIgnoresTheFuture(t *testing.T) {
	c := loadHistoryCorpus(t)
	w := DefaultWeights()

	for _, k := range []int{1, 2, 5, 12, 25, 45, 50} {
		target := c.target(k)
		prior := target.PriorSessions()

		var fromEverything, fromTheTime []Signals
		for _, handle := range c.handlesIn(k) {
			n := c.messagesIn(handle, k)

			// The corpus as it stands today: fifty streams, including the
			// twenty-odd that happened after session k.
			fromEverything = append(fromEverything, DeriveSignals(c.history(handle), target, n))

			// The corpus as it stood on the night.
			truncated := HandleHistory{Handle: handle}
			for _, a := range c.attend[handle] {
				if a.SessionOrdinal < k {
					truncated.Sessions = append(truncated.Sessions, a)
				}
			}
			fromTheTime = append(fromTheTime, DeriveSignals(truncated, target, n))
		}

		if !reflect.DeepEqual(RankAuthors(fromEverything, prior, w), RankAuthors(fromTheTime, prior, w)) {
			t.Errorf("session %d: the ranking changed once later streams were captured", k)
		}
	}
}

// TestRankingIsDeterministic catches map iteration order leaking into the
// output. A recap that reshuffles between two runs over the same log destroys
// the trust the attribution rules exist to protect.
func TestRankingIsDeterministic(t *testing.T) {
	c := loadHistoryCorpus(t)
	prior := c.target(50).PriorSessions()

	first := RankAuthors(c.signalsFor(50, false), prior, DefaultWeights())
	for i := 0; i < 100; i++ {
		if got := RankAuthors(c.signalsFor(50, false), prior, DefaultWeights()); !reflect.DeepEqual(got, first) {
			t.Fatalf("run %d produced a different ranking", i)
		}
	}
}

// TestScoreMonotonicInRecentAttendance: someone who has been at every one of the
// last j streams never scores below someone who has been at every one of the
// last j-1.
//
// The general claim — that any extra attended session raises a score — is FALSE
// and deliberately so. Filling in the session before last closes a gap, and
// closing a gap costs the Return component: coming back after four streams away
// is only meaningful because of the four streams away. This test pins the
// property that actually holds.
func TestScoreMonotonicInRecentAttendance(t *testing.T) {
	const target = 30
	w := DefaultWeights()
	ts := TargetSession{Ordinal: target, Date: day(target)}

	prevScore := math.Inf(-1)
	for j := 1; j <= 20; j++ {
		h := HandleHistory{Handle: "x"}
		for o := target - j; o < target; o++ {
			h.Sessions = append(h.Sessions, Attendance{SessionOrdinal: o, Date: day(o), MessageCount: 3})
		}
		s := DeriveSignals(h, ts, 3)
		if s.ReturnedAfterGap {
			t.Fatalf("j=%d: an unbroken run of recent streams must not read as a return", j)
		}

		score := ScoreAuthor(s, ts.PriorSessions(), w).Score
		if score < prevScore {
			t.Errorf("attending the last %d streams scores %.6f, below the last %d at %.6f",
				j, score, j-1, prevScore)
		}
		prevScore = score
	}
}

// TestScoreMonotonicWhenFillingAHole is the other half: adding an attendance
// between a handle's first and last appearance never lowers their score. It
// moves no boundary, so loyalty, presence and streak can only rise.
func TestScoreMonotonicWhenFillingAHole(t *testing.T) {
	const target = 30
	w := DefaultWeights()
	ts := TargetSession{Ordinal: target, Date: day(target)}

	// Attends 5 and 25, then gains 10, 15, 20 one at a time.
	attended := []int{5, 25}
	prevScore := math.Inf(-1)
	for _, add := range []int{0, 10, 15, 20} {
		if add != 0 {
			attended = append(attended, add)
		}
		h := HandleHistory{Handle: "x"}
		for _, o := range attended {
			h.Sessions = append(h.Sessions, Attendance{SessionOrdinal: o, Date: day(o), MessageCount: 2})
		}
		score := ScoreAuthor(DeriveSignals(h, ts, 2), ts.PriorSessions(), w).Score
		if score < prevScore {
			t.Errorf("adding session %d lowered the score from %.6f to %.6f", add, prevScore, score)
		}
		prevScore = score
	}
}

// TestVolumeCannotBuyStanding is the spam guard stated as a ranking property.
//
// Bmiss hands us no follow age and no sub tenure, so without a hard cap the
// person at the top of the recap is simply whoever typed most — a spam
// leaderboard with a warm title.
func TestVolumeCannotBuyStanding(t *testing.T) {
	const target = 30
	w := DefaultWeights()
	ts := TargetSession{Ordinal: target, Date: day(target)}

	history := func(handle string, ordinals []int, perSession int) HandleHistory {
		h := HandleHistory{Handle: handle}
		for _, o := range ordinals {
			h.Sessions = append(h.Sessions, Attendance{SessionOrdinal: o, Date: day(o), MessageCount: perSession})
		}
		return h
	}

	// The regular: fifteen streams, three messages each. Unremarkable, present.
	var regularOrdinals []int
	for o := 15; o < target; o++ {
		regularOrdinals = append(regularOrdinals, o)
	}
	regular := DeriveSignals(history("steady", regularOrdinals, 3), ts, 3)

	// The spammer: turned up twice and typed four hundred lines tonight.
	spammer := DeriveSignals(history("dev_null", []int{28, 29}, 400), ts, 400)

	ranked := RankAuthors([]Signals{spammer, regular}, ts.PriorSessions(), w)
	if ranked[0].Handle != "steady" {
		t.Errorf("400 messages outranked a fifteen-stream regular: %+v", ranked)
	}

	// And with history held equal, four hundred messages may buy at most the
	// whole Volume weight over three. That ceiling is the guarantee.
	loud := DeriveSignals(history("loud", regularOrdinals, 3), ts, 400)
	quiet := DeriveSignals(history("quiet", regularOrdinals, 3), ts, 3)
	gain := ScoreAuthor(loud, ts.PriorSessions(), w).Score - ScoreAuthor(quiet, ts.PriorSessions(), w).Score
	if gain > w.Volume+1e-9 {
		t.Errorf("volume bought %.6f of score, more than the %.2f cap allows", gain, w.Volume)
	}
}

// TestTierNoneSaysNothing is the thin-corpus case, and passing it means the
// product is honest on night one.
//
// On a channel's first captured stream every handle is a first-time speaker and
// nobody has any history at all. A weighted sum that produced a confident order
// there would be inventing a relationship out of a message count. The correct
// output is a near-flat ranking and no gated sections, and no copy anywhere
// admitting to either — announcing thinness makes a thin recap worse.
func TestTierNoneSaysNothing(t *testing.T) {
	w := DefaultWeights()
	ts := TargetSession{Ordinal: 1, Date: day(1)}

	if ts.PriorSessions() != 0 {
		t.Fatalf("the first captured session must have 0 prior sessions, got %d", ts.PriorSessions())
	}
	tier := TierFor(ts.PriorSessions())
	if tier != TierNone {
		t.Fatalf("TierFor(0) = %v, want TierNone", tier)
	}

	var sigs []Signals
	for i := 1; i <= 40; i++ {
		h := HandleHistory{Handle: string(rune('a'+i%26)) + "_" + string(rune('0'+i%10))}
		sigs = append(sigs, DeriveSignals(h, ts, i)) // 1 to 40 messages each
	}
	ranked := RankAuthors(sigs, ts.PriorSessions(), w)

	high, low := ranked[0].Score, ranked[len(ranked)-1].Score
	for _, a := range ranked {
		if a.Components.Shrink != 0 {
			t.Fatalf("%s: shrink = %v with no prior sessions, want exactly 0", a.Handle, a.Components.Shrink)
		}
		if !a.Signals.FirstTimeSpeaker {
			t.Fatalf("%s: everybody on stream one is a first-time speaker", a.Handle)
		}
		if a.Components.Loyalty != 0 || a.Components.Presence == 0 {
			// Presence is nonzero but multiplied out by the shrink; loyalty is
			// undefined with no prior attendance and must read as 0.
			t.Fatalf("%s: unexpected components %+v", a.Handle, a.Components)
		}
	}

	// Nothing but tonight's capped message count can separate anybody, so the
	// whole spread is bounded by the Volume weight.
	if spread := high - low; spread > w.Volume+1e-9 {
		t.Errorf("scores spread %.6f on a first stream, more than the %.2f volume weight",
			spread, w.Volume)
	}

	for _, s := range []Section{SectionWhoCameBack, SectionNewVoices, SectionStreaks, SectionGapInMonths} {
		if AllowsSection(tier, s) {
			t.Errorf("section %q is eligible at TierNone", s)
		}
	}
	for _, a := range ranked {
		if got := StandingText(BadgeFor(a.Signals, tier)); got != "" {
			t.Errorf("%s got standing %q on a channel's first stream", a.Handle, got)
		}
	}
}

// TestOptOutMovesNobodyElse is why scoring is per author. Honouring an opt-out
// has to be free: if dropping one handle reshuffled everyone below them, an
// opt-out would quietly rewrite somebody else's recap.
func TestOptOutMovesNobodyElse(t *testing.T) {
	c := loadHistoryCorpus(t)
	prior := c.target(50).PriorSessions()
	w := DefaultWeights()

	if !c.optedOut["ghost"] {
		t.Fatal("ghost is not in optouts.json; this test would pass vacuously")
	}

	withGhost := RankAuthors(c.signalsFor(50, true), prior, w)
	withoutGhost := RankAuthors(c.signalsFor(50, false), prior, w)

	if len(withGhost) != len(withoutGhost)+1 {
		t.Fatalf("dropping ghost removed %d handles, want 1", len(withGhost)-len(withoutGhost))
	}

	scores := map[string]float64{}
	for _, a := range withGhost {
		scores[a.Handle] = a.Score
	}
	for _, a := range withoutGhost {
		if a.Handle == "ghost" {
			t.Fatal("ghost survived the opt-out filter")
		}
		if scores[a.Handle] != a.Score {
			t.Errorf("%s scored %.9f with ghost present and %.9f without", a.Handle, scores[a.Handle], a.Score)
		}
	}

	// The opt-out has to hold in the badge copy too, not only in the quote
	// list: ghost has the longest active streak in the corpus, so a leak would
	// show up as a streak line naming them.
	for _, a := range withoutGhost {
		if BadgeFor(a.Signals, TierFor(prior)).Kind != BadgeNone && a.Handle == "ghost" {
			t.Error("ghost got a standing badge")
		}
	}
}

func round4(v float64) float64 {
	return math.Round(v*1e4) / 1e4
}
