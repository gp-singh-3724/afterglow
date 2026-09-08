// Package recap turns a captured session into a ranked, attributable recap.
//
// This file is the relationship layer. PROJECT.md §4 is explicit that ranking
// is by relationship rather than by sentiment, and on Bmiss there is no follow
// age, no subscriber tenure and no mod status to read: every signal here is
// derived by observing the same handles across many captured streams.
//
// Two consequences shape the whole file:
//
//   - Nothing in it holds message text. Signals are integers, durations and
//     booleans about attendance. Presence outlives raw chat under the retention
//     policy, and the only reason that is acceptable is that presence is a few
//     counters rather than what somebody said.
//
//   - Early on the corpus is tiny. On the first captured stream every handle is
//     a first-time speaker and "streams seen in" is 1 for everyone. A confident
//     weighted sum over that would announce forty new voices as if it meant
//     something. CorpusTier exists to gate what the page is allowed to claim,
//     and the shrink factor in score.go stops the claim being made loudly.
package recap

import (
	"sort"
	"time"
)

// ReturnGapSessions is how many consecutive sessions a handle must miss before
// coming back counts as coming back. Below this it is an ordinary week off, and
// calling it out would cheapen the section for the people it is meant for.
//
// testdata/gen/make_history.py holds the same constant; the corpus's "steady"
// persona sits deliberately just under it.
const ReturnGapSessions = 4

// Attendance is one captured session a handle was present in. There is no text
// field and there must never be one.
type Attendance struct {
	// SessionOrdinal is the session's 1-based position in the channel's
	// captured history, as store.SessionOrdinal reports it. "Your last 50
	// streams" always means the last 50 we captured; we never pretend to know
	// about streams we did not see.
	SessionOrdinal int
	Date           time.Time
	MessageCount   int
}

// HandleHistory is everything the scorer knows about one handle.
//
// Sessions may be in any order and may include sessions at or after the target;
// DeriveSignals ignores those rather than trusting the caller to have trimmed
// them. That is what makes a regenerated recap byte-identical to the original.
type HandleHistory struct {
	Handle   string
	Sessions []Attendance
}

// TargetSession is the session being recapped.
type TargetSession struct {
	Ordinal int // 1-based position in the channel's captured history
	Date    time.Time
}

// PriorSessions is how many captured sessions came before this one. It is the
// depth of the corpus the scorer is allowed to reason from.
func (t TargetSession) PriorSessions() int {
	if t.Ordinal < 1 {
		return 0
	}
	return t.Ordinal - 1
}

// Signals is one handle's relationship with one channel, as integers.
type Signals struct {
	Handle string

	// SessionsSeen counts every captured session this handle was present in,
	// counting tonight when they spoke tonight. It is the first number in
	// "here for 12 of your last 14".
	SessionsSeen int

	// MessagesPrior and MessagesThis are kept apart because they are used
	// differently: volume only ever contributes as tonight's capped count, and
	// the prior total is context rather than a ranking input.
	MessagesPrior int
	MessagesThis  int

	// FirstSeen and LastSeen are session ordinals and are both STRICTLY EARLIER
	// than the target. Tonight is excluded on purpose: a gap measured from a
	// session the handle is sitting in would always be zero. Both are 0 when
	// the handle has no history at all.
	FirstSeen int
	LastSeen  int

	// TenureDays is calendar days from the FirstSeen session to tonight.
	TenureDays int

	// SessionsSinceFirst is every captured session from FirstSeen through
	// tonight inclusive — the denominator of LoyaltyRate, and the second number
	// in "here for 12 of your last 14".
	SessionsSinceFirst int

	// LoyaltyRate is SessionsSeen / SessionsSinceFirst.
	//
	// It exists for the thin corpus. Eight of the eight streams since someone
	// showed up survives a shallow history far better than an absolute count
	// does, because it does not punish a regular for having found the channel
	// recently.
	//
	// It is 0, not 1, for a handle with no prior attendance. One of one is
	// arithmetically true and evidentially worthless, and rewarding it would
	// double-count with FirstTimeSpeaker, which is the signal that case
	// actually belongs to.
	LoyaltyRate float64

	// Streak is the run of consecutive attended sessions ending at the handle's
	// most recent attendance, counting tonight when they spoke tonight.
	Streak int

	// LongestGapSessions is the most consecutive sessions ever missed between
	// two attendances.
	LongestGapSessions int

	// GapSessions and GapDays measure the run of sessions missed immediately
	// before tonight, from LastSeen.
	GapSessions int
	GapDays     int

	// ReturnedAfterGap is true only for someone who is here tonight, has been
	// here before, and missed at least ReturnGapSessions in between.
	ReturnedAfterGap bool

	// FirstTimeSpeaker is true for someone here tonight with no earlier
	// attendance at all. PROJECT.md calls this the most emotionally loaded
	// signal, and it is the only relationship signal fully observable from a
	// single captured stream.
	FirstTimeSpeaker bool
}

// DeriveSignals reduces one handle's attendance to Signals.
//
// It is pure: no database, no clock, no randomness, and it does not modify h.
// Everything it needs about "now" comes from t, so scoring the same session
// from a corpus of 1..k and from a corpus of 1..n for any n > k produces
// byte-identical output. That is what stops a recap changing when it is
// regenerated a week later.
//
// Opted-out handles must be removed from the input before this is called. This
// function has no way to know about an opt-out and must not grow one: the
// registry lives in the store, and an opt-out has to be honoured in counts,
// streaks and who-came-back, not only in quotes.
func DeriveSignals(h HandleHistory, t TargetSession, messagesThisSession int) Signals {
	prior := priorAttendance(h, t.Ordinal)
	presentTonight := messagesThisSession > 0

	s := Signals{
		Handle:       h.Handle,
		MessagesThis: messagesThisSession,
	}
	for _, a := range prior {
		s.MessagesPrior += a.MessageCount
	}

	s.SessionsSeen = len(prior)
	if presentTonight {
		s.SessionsSeen++
	}

	if len(prior) > 0 {
		s.FirstSeen = prior[0].SessionOrdinal
		s.LastSeen = prior[len(prior)-1].SessionOrdinal
		s.TenureDays = wholeDaysBetween(prior[0].Date, t.Date)
		s.SessionsSinceFirst = t.Ordinal - s.FirstSeen + 1
		s.LoyaltyRate = float64(s.SessionsSeen) / float64(s.SessionsSinceFirst)
		s.GapSessions = t.Ordinal - s.LastSeen - 1
		s.GapDays = wholeDaysBetween(prior[len(prior)-1].Date, t.Date)
	} else if presentTonight {
		s.SessionsSinceFirst = 1
	}

	ordinals := make([]int, 0, len(prior)+1)
	for _, a := range prior {
		ordinals = append(ordinals, a.SessionOrdinal)
	}
	if presentTonight {
		ordinals = append(ordinals, t.Ordinal)
	}
	s.Streak = trailingRun(ordinals)
	s.LongestGapSessions = longestGap(ordinals)

	s.ReturnedAfterGap = presentTonight && s.LastSeen > 0 && s.GapSessions >= ReturnGapSessions
	s.FirstTimeSpeaker = presentTonight && len(prior) == 0

	return s
}

// priorAttendance returns h's attendance strictly before targetOrdinal, sorted
// and deduplicated by ordinal, without touching h.Sessions.
func priorAttendance(h HandleHistory, targetOrdinal int) []Attendance {
	out := make([]Attendance, 0, len(h.Sessions))
	for _, a := range h.Sessions {
		if a.SessionOrdinal > 0 && a.SessionOrdinal < targetOrdinal {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SessionOrdinal < out[j].SessionOrdinal })

	// A handle can hold several presence rows for one session when a stream was
	// captured by more than one run. Attendance is per session, so fold them.
	folded := out[:0]
	for _, a := range out {
		if n := len(folded); n > 0 && folded[n-1].SessionOrdinal == a.SessionOrdinal {
			folded[n-1].MessageCount += a.MessageCount
			continue
		}
		folded = append(folded, a)
	}
	return folded
}

// trailingRun counts consecutive ordinals at the end of a sorted slice.
func trailingRun(ordinals []int) int {
	if len(ordinals) == 0 {
		return 0
	}
	run := 1
	for i := len(ordinals) - 1; i > 0; i-- {
		if ordinals[i]-ordinals[i-1] != 1 {
			break
		}
		run++
	}
	return run
}

// longestGap returns the most consecutive ordinals missing between two entries.
func longestGap(ordinals []int) int {
	longest := 0
	for i := 1; i < len(ordinals); i++ {
		if missed := ordinals[i] - ordinals[i-1] - 1; missed > longest {
			longest = missed
		}
	}
	return longest
}

// wholeDaysBetween counts whole 24-hour days from earlier to later, floored at
// zero. Capture times drift by minutes between streams, so a truncating
// duration division is what keeps a weekly stream reading as exactly 7 days.
func wholeDaysBetween(earlier, later time.Time) int {
	d := later.Sub(earlier)
	if d <= 0 {
		return 0
	}
	return int(d / (24 * time.Hour))
}

// CorpusTier is how much captured history the channel has, and therefore how
// much the page is allowed to say.
//
// The boundaries are judgement calls, not arithmetic: below two prior streams
// there is no such thing as a returning viewer, and a streak is not a streak
// until there are enough streams for missing one to have been possible.
type CorpusTier int

const (
	// TierNone is 0 or 1 prior sessions. Every handle looks identical to every
	// other and the ranking has nothing to say. That is the correct answer, not
	// a failure to compute one.
	TierNone CorpusTier = iota
	TierEmerging
	TierUsable
	TierMature
)

// TierFor classifies a channel by how many sessions it has captured before the
// one being recapped.
func TierFor(priorSessions int) CorpusTier {
	switch {
	case priorSessions >= 12:
		return TierMature
	case priorSessions >= 5:
		return TierUsable
	case priorSessions >= 2:
		return TierEmerging
	default:
		return TierNone
	}
}

// Section is a part of the recap page whose claim depends on cross-stream
// history.
type Section string

const (
	SectionWhoCameBack Section = "who_came_back"
	SectionNewVoices   Section = "new_voices"
	SectionStreaks     Section = "streaks"

	// SectionGapInMonths is phrasing rather than a block of the page: "back
	// after 4 months" asserts we were watching for those four months. Below a
	// mature corpus the same return is phrased in streams, which is a claim we
	// can always back.
	SectionGapInMonths Section = "gap_in_months"
)

// AllowsSection reports whether a tier's history is deep enough to support a
// section's claim.
//
// A section below its tier is OMITTED SILENTLY. There is no "not enough data
// yet" copy anywhere in this product: announcing thinness makes a thin recap
// worse, and PROJECT.md §9 already names a thin recap as the main risk.
func AllowsSection(tier CorpusTier, s Section) bool {
	switch s {
	case SectionWhoCameBack, SectionNewVoices:
		return tier >= TierEmerging
	case SectionStreaks:
		return tier >= TierUsable
	case SectionGapInMonths:
		return tier >= TierMature
	default:
		// An unknown section is not a section we can vouch for.
		return false
	}
}
