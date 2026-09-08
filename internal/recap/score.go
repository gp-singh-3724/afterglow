package recap

import (
	"math"
	"sort"
)

// Weights is the whole ranking model in one struct, so that a reviewer can see
// every number that moves a viewer up or down the page without reading code.
//
// The weighted terms are deliberately not normalised to sum to 1. A score has no
// meaning on its own; only the order it produces does, and normalising would
// invite someone to render it as a percentage.
type Weights struct {
	// Weighted components, each fed a value already normalised to [0,1].
	Presence  float64
	Loyalty   float64
	Tenure    float64
	Volume    float64
	Return    float64
	FirstTime float64
	Streak    float64

	// ShrinkK is the k in the n/(n+k) shrink applied to every cross-stream
	// component, where n is the number of sessions captured before tonight.
	ShrinkK float64

	// PresenceSaturation is the attendance count at which the presence
	// component reaches 1. Presence is logarithmic, so the gap between 1 and 5
	// streams matters far more than the gap between 45 and 50 — which is how
	// showing up feels.
	PresenceSaturation int

	// TenureCapDays stops a viewer from two years ago outranking this year's
	// regulars purely by having existed.
	TenureCapDays int

	// VolumeCapMessages is a HARD cap, and it is the single most important
	// number here. Bmiss gives no relationship metadata, so without a cap the
	// top relationship on the page is simply whoever typed most, and the recap
	// becomes a spam leaderboard. Ten distinct messages and four hundred score
	// the same.
	VolumeCapMessages int

	// StreakCapSessions is where a streak stops earning more. Ten weeks in a
	// row is already the strongest thing we can observe.
	StreakCapSessions int
}

// DefaultWeights is the shipping model. Changing any number here changes the
// golden ranking in testdata/bmiss/history/expected_ranking.json, which is the
// point: a weight change has to arrive as a reviewable diff of who moved.
func DefaultWeights() Weights {
	return Weights{
		Presence:  0.30,
		Loyalty:   0.25,
		Tenure:    0.10,
		Volume:    0.08,
		Return:    0.15,
		FirstTime: 0.20,
		Streak:    0.12,

		ShrinkK:            4,
		PresenceSaturation: 50,
		TenureCapDays:      365,
		VolumeCapMessages:  10,
		StreakCapSessions:  10,
	}
}

// Components is each normalised input before its weight and before the shrink,
// kept alongside the score so that "why is this person top" is answerable
// without re-running anything.
type Components struct {
	Presence  float64
	Loyalty   float64
	Tenure    float64
	Volume    float64
	Return    float64
	FirstTime float64
	Streak    float64

	// Shrink is the factor applied to every component except Volume and
	// FirstTime.
	Shrink float64
}

// AuthorScore is one handle's place in the ranking.
type AuthorScore struct {
	Handle     string
	Score      float64
	Components Components
	Signals    Signals
}

// ScoreAuthor scores one handle against a corpus of priorSessions captured
// streams.
//
// Every cross-stream component is multiplied by n/(n+k). It is a continuous
// shrink rather than a tier switch on purpose: a cliff at a tier boundary would
// mean a channel's twelfth stream reshuffled everybody for no reason a viewer
// did anything to cause. At n=0 the factor is exactly 0, so on a channel's first
// captured stream the history components contribute nothing at all rather than
// contributing noise.
//
// Volume and FirstTime are NOT shrunk. Both are fully observable from the single
// stream in front of us, so there is no thin-corpus uncertainty to discount:
// tonight's message count is tonight's message count, and PROJECT.md calls
// someone speaking for the first time the most emotionally loaded signal we
// have. Shrinking it would make a channel's early recaps say nothing at all.
func ScoreAuthor(s Signals, priorSessions int, w Weights) AuthorScore {
	if priorSessions < 0 {
		priorSessions = 0
	}
	n := float64(priorSessions)
	shrink := n / (n + w.ShrinkK)

	c := Components{
		Presence:  logSaturate(s.SessionsSeen, w.PresenceSaturation),
		Loyalty:   clamp01(s.LoyaltyRate),
		Tenure:    ratio(s.TenureDays, w.TenureCapDays),
		Volume:    ratio(s.MessagesThis, w.VolumeCapMessages),
		Return:    boolTo1(s.ReturnedAfterGap),
		FirstTime: boolTo1(s.FirstTimeSpeaker),
		Streak:    ratio(s.Streak, w.StreakCapSessions),
		Shrink:    shrink,
	}

	score := shrink*(w.Presence*c.Presence+
		w.Loyalty*c.Loyalty+
		w.Tenure*c.Tenure+
		w.Return*c.Return+
		w.Streak*c.Streak) +
		w.Volume*c.Volume +
		w.FirstTime*c.FirstTime

	return AuthorScore{Handle: s.Handle, Score: score, Components: c, Signals: s}
}

// RankAuthors scores every handle and orders them, highest first.
//
// Ties break on Handle so the order is total and reproducible. Nothing here
// reads a map, so the same input produces the same slice every time — a recap
// that reshuffles itself between two runs over the same log would make the page
// untrustworthy in exactly the way attribution is meant to prevent.
//
// Scoring is per author: no component depends on the other authors in the
// slice. That is what lets an opted-out handle be dropped from the input
// without moving anybody else.
func RankAuthors(sigs []Signals, priorSessions int, w Weights) []AuthorScore {
	out := make([]AuthorScore, 0, len(sigs))
	for _, s := range sigs {
		out = append(out, ScoreAuthor(s, priorSessions, w))
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].Handle < out[j].Handle
	})
	return out
}

// logSaturate maps a count onto [0,1] logarithmically, reaching 1 at saturation.
func logSaturate(count, saturation int) float64 {
	if count <= 0 || saturation <= 0 {
		return 0
	}
	v := math.Log1p(float64(count)) / math.Log1p(float64(saturation))
	return clamp01(v)
}

// ratio maps a count onto [0,1] against a hard cap.
func ratio(count, limit int) float64 {
	if count <= 0 || limit <= 0 {
		return 0
	}
	return clamp01(float64(count) / float64(limit))
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func boolTo1(b bool) float64 {
	if b {
		return 1
	}
	return 0
}
