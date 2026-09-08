package recap

import "fmt"

// Standing is the line of copy beside a quote: "here for 12 of your last 14",
// "back after 4 months", "first time saying anything".
//
// THE MODEL NEVER TOUCHES THIS PATH. A Badge carries integers and nothing else;
// StandingText turns those integers into one of a fixed, auditable set of format
// strings in this file. Nothing a viewer wrote and nothing a model produced can
// reach it.
//
// That is deliberate. "The model selects; it never writes" is easy to hold for
// the quotes themselves and easy to lose for the copy around them, and a
// hallucinated standing — "one of your oldest supporters" for someone who turned
// up last week — is the same product-destroying lie as a hallucinated quote,
// just harder to spot. Templating the surrounding copy is explicitly allowed;
// generating it is not.

// BadgeKind selects which of the fixed formats a badge renders as.
type BadgeKind int

const (
	// BadgeNone renders as the empty string. A viewer with nothing we can
	// honestly claim gets no line, silently.
	BadgeNone BadgeKind = iota
	BadgeFirstTime
	BadgeBackAfterMonths
	BadgeBackAfterStreams
	BadgeSinceFirstStream
	BadgeAttendance
	BadgeStreak
)

// Badge is a standing claim reduced to integers.
type Badge struct {
	Kind BadgeKind

	// A and B are the numbers the claim needs: 12 and 14 in "here for 12 of
	// your last 14", the month count in "back after 4 months".
	A, B int

	// Since is the session ordinal the claim is measured from, 0 when the claim
	// is not measured from one. BadgeSinceFirstStream renders only when it is 1.
	Since int
}

// StandingText renders a badge. An unknown kind renders as the empty string:
// when we cannot say what somebody's standing is, we say nothing rather than
// guess at it.
func StandingText(b Badge) string {
	switch b.Kind {
	case BadgeFirstTime:
		return "first time saying anything"
	case BadgeBackAfterMonths:
		return fmt.Sprintf("back after %d %s", b.A, plural(b.A, "month", "months"))
	case BadgeBackAfterStreams:
		return fmt.Sprintf("back after %d %s away", b.A, plural(b.A, "stream", "streams"))
	case BadgeSinceFirstStream:
		if b.Since != 1 {
			return ""
		}
		return "here since your very first stream"
	case BadgeAttendance:
		return fmt.Sprintf("here for %d of your last %d", b.A, b.B)
	case BadgeStreak:
		return fmt.Sprintf("%d streams in a row", b.A)
	default:
		return ""
	}
}

// monthDays is the divisor that turns a gap in days into a gap in months. It is
// a round 30 rather than 30.44 because the number is being read aloud, not
// audited, and rounding up a seven-month absence to eight would be a claim we
// cannot support.
const monthDays = 30

// gapMonthsFloor is the shortest gap we will phrase in months. Below it, "back
// after 1 month" reads as a longer absence than it was.
const gapMonthsFloor = 60

// BadgeFor picks the strongest claim a handle's signals support that the
// channel's corpus is deep enough to back.
//
// The order is the order of emotional weight, and it is also the order of how
// hard each claim is to earn. Every branch is additionally gated on
// AllowsSection, so a young channel silently produces BadgeNone rather than
// claiming a streak out of four captured streams.
func BadgeFor(s Signals, tier CorpusTier) Badge {
	switch {
	case s.FirstTimeSpeaker && AllowsSection(tier, SectionNewVoices):
		return Badge{Kind: BadgeFirstTime}

	case s.ReturnedAfterGap && AllowsSection(tier, SectionWhoCameBack):
		if AllowsSection(tier, SectionGapInMonths) && s.GapDays >= gapMonthsFloor {
			return Badge{Kind: BadgeBackAfterMonths, A: s.GapDays / monthDays, Since: s.LastSeen}
		}
		// A gap in streams is a count of streams we actually captured, so it is
		// a claim we can back at any corpus depth that allows the section.
		return Badge{Kind: BadgeBackAfterStreams, A: s.GapSessions, Since: s.LastSeen}

	case s.FirstSeen == 1 && s.SessionsSeen >= 3 &&
		s.SessionsSeen == s.SessionsSinceFirst && AllowsSection(tier, SectionStreaks):
		// Never missed one, ever. Rarer and warmer than any count.
		return Badge{Kind: BadgeSinceFirstStream, A: s.SessionsSeen, Since: s.FirstSeen}

	case s.SessionsSeen >= 2 && s.SessionsSinceFirst > s.SessionsSeen &&
		AllowsSection(tier, SectionStreaks):
		return Badge{Kind: BadgeAttendance, A: s.SessionsSeen, B: s.SessionsSinceFirst, Since: s.FirstSeen}

	case s.Streak >= 2 && AllowsSection(tier, SectionStreaks):
		return Badge{Kind: BadgeStreak, A: s.Streak}

	default:
		return Badge{Kind: BadgeNone}
	}
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
