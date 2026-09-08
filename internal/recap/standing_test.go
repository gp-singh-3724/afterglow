package recap

import "testing"

// TestStandingTextIsAClosedSet renders every badge shape. Read this table
// whenever it changes: these strings are the only words on the recap page that
// nobody typed, so every one of them has to be a claim the integers beside it
// can back.
func TestStandingTextIsAClosedSet(t *testing.T) {
	for _, tc := range []struct {
		name  string
		badge Badge
		want  string
	}{
		{"none renders nothing", Badge{Kind: BadgeNone}, ""},
		{"first time", Badge{Kind: BadgeFirstTime}, "first time saying anything"},
		{"months", Badge{Kind: BadgeBackAfterMonths, A: 4}, "back after 4 months"},
		{"one month", Badge{Kind: BadgeBackAfterMonths, A: 1}, "back after 1 month"},
		{"streams away", Badge{Kind: BadgeBackAfterStreams, A: 6}, "back after 6 streams away"},
		{"one stream away", Badge{Kind: BadgeBackAfterStreams, A: 1}, "back after 1 stream away"},
		{"since the first", Badge{Kind: BadgeSinceFirstStream, Since: 1}, "here since your very first stream"},
		{"attendance", Badge{Kind: BadgeAttendance, A: 12, B: 14}, "here for 12 of your last 14"},
		{"the PROJECT.md example", Badge{Kind: BadgeAttendance, A: 47, B: 50}, "here for 47 of your last 50"},
		{"streak", Badge{Kind: BadgeStreak, A: 9}, "9 streams in a row"},

		// A "since your very first stream" badge measured from anywhere but
		// stream one is a claim we cannot back, so it renders as nothing rather
		// than as an approximation.
		{"since, but not the first", Badge{Kind: BadgeSinceFirstStream, Since: 4}, ""},
		{"unknown kind", Badge{Kind: BadgeKind(99)}, ""},
	} {
		if got := StandingText(tc.badge); got != tc.want {
			t.Errorf("%s: StandingText(%+v) = %q, want %q", tc.name, tc.badge, got, tc.want)
		}
	}
}

// TestBadgeForPicksTheStrongestClaim walks the priority order with hand-built
// signals, so a reordering shows up as a copy change rather than as a silent
// downgrade for the people it matters most to.
func TestBadgeForPicksTheStrongestClaim(t *testing.T) {
	for _, tc := range []struct {
		name string
		sig  Signals
		tier CorpusTier
		want string
	}{
		{
			name: "a first-time speaker beats everything",
			sig:  Signals{FirstTimeSpeaker: true, SessionsSeen: 1, SessionsSinceFirst: 1},
			tier: TierMature,
			want: "first time saying anything",
		},
		{
			name: "a long return is phrased in months once the corpus can back it",
			sig: Signals{SessionsSeen: 13, SessionsSinceFirst: 45, FirstSeen: 1, LastSeen: 12,
				GapSessions: 32, GapDays: 231, ReturnedAfterGap: true},
			tier: TierMature,
			want: "back after 7 months",
		},
		{
			name: "the same return is phrased in streams below a mature corpus",
			sig: Signals{SessionsSeen: 3, SessionsSinceFirst: 8, FirstSeen: 1, LastSeen: 2,
				GapSessions: 5, GapDays: 40, ReturnedAfterGap: true},
			tier: TierUsable,
			want: "back after 5 streams away",
		},
		{
			name: "a short return stays in streams even at a mature corpus",
			sig: Signals{SessionsSeen: 20, SessionsSinceFirst: 40, FirstSeen: 1, LastSeen: 35,
				GapSessions: 4, GapDays: 35, ReturnedAfterGap: true},
			tier: TierMature,
			want: "back after 4 streams away",
		},
		{
			name: "never missed one, ever",
			sig:  Signals{SessionsSeen: 9, SessionsSinceFirst: 9, FirstSeen: 1, LastSeen: 8, Streak: 9},
			tier: TierMature,
			want: "here since your very first stream",
		},
		{
			name: "the PROJECT.md regular",
			sig:  Signals{SessionsSeen: 47, SessionsSinceFirst: 50, FirstSeen: 1, LastSeen: 49, Streak: 9},
			tier: TierMature,
			want: "here for 47 of your last 50",
		},
		{
			name: "perfect attendance since somewhere other than stream one falls back to the streak",
			sig:  Signals{SessionsSeen: 30, SessionsSinceFirst: 30, FirstSeen: 21, LastSeen: 49, Streak: 30},
			tier: TierMature,
			want: "30 streams in a row",
		},
		{
			name: "a single appearance claims nothing",
			sig:  Signals{SessionsSeen: 1, SessionsSinceFirst: 40, FirstSeen: 1, LastSeen: 1},
			tier: TierMature,
			want: "",
		},
	} {
		if got := StandingText(BadgeFor(tc.sig, tc.tier)); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

// TestBadgeForRespectsTheTier is the gate. The same signals must go quiet on a
// channel that has not been captured long enough to back the claim, and go
// quiet SILENTLY — there is no "not enough data yet" string in this file to
// return.
func TestBadgeForRespectsTheTier(t *testing.T) {
	regular := Signals{SessionsSeen: 4, SessionsSinceFirst: 5, FirstSeen: 1, LastSeen: 4, Streak: 3}
	newcomer := Signals{FirstTimeSpeaker: true, SessionsSeen: 1, SessionsSinceFirst: 1}
	returner := Signals{SessionsSeen: 3, SessionsSinceFirst: 12, FirstSeen: 1, LastSeen: 6,
		GapSessions: 5, GapDays: 90, ReturnedAfterGap: true}

	for _, tc := range []struct {
		tier CorpusTier
		sig  Signals
		want string
	}{
		{TierNone, newcomer, ""},
		{TierNone, returner, ""},
		{TierNone, regular, ""},

		{TierEmerging, newcomer, "first time saying anything"},
		{TierEmerging, returner, "back after 5 streams away"}, // months need a mature corpus
		{TierEmerging, regular, ""},                           // attendance is a streaks-tier claim

		{TierUsable, regular, "here for 4 of your last 5"},
		{TierUsable, returner, "back after 5 streams away"},

		{TierMature, returner, "back after 3 months"},
	} {
		if got := StandingText(BadgeFor(tc.sig, tc.tier)); got != tc.want {
			t.Errorf("tier %v: got %q, want %q", tc.tier, got, tc.want)
		}
	}
}

// TestBadgeForCorpusPersonas checks the copy against the real fixture history
// rather than against hand-built structs, so the numbers on the page are the
// numbers the pipeline would derive.
func TestBadgeForCorpusPersonas(t *testing.T) {
	c := loadHistoryCorpus(t)

	for _, tc := range []struct {
		target int
		handle string
		want   string
	}{
		{50, "kai", "here for 47 of your last 50"},
		{50, "newvoice", "first time saying anything"},
		{45, "mira", "back after 7 months"},
		{50, "steady", "here for 20 of your last 50"},
	} {
		ts := c.target(tc.target)
		s := DeriveSignals(c.history(tc.handle), ts, c.messagesIn(tc.handle, tc.target))
		if got := StandingText(BadgeFor(s, TierFor(ts.PriorSessions()))); got != tc.want {
			t.Errorf("session %d, %s: got %q, want %q", tc.target, tc.handle, got, tc.want)
		}
	}
}
