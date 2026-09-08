package recap

import (
	"path/filepath"
	"testing"
	"time"
)

// expectedSignals mirrors testdata/bmiss/history/expected_signals.json. The
// generator computes it from the persona rules, this package computes it from
// the parsed files: agreement means two independent derivations agree, not that
// one was copied from the other.
type expectedSignals struct {
	Corpus struct {
		Streams           int      `json:"streams"`
		ReturnGapSessions int      `json:"return_gap_sessions"`
		OptedOut          []string `json:"opted_out"`
	} `json:"corpus"`
	Targets []struct {
		TargetSession  int `json:"target_session"`
		PriorSessions  int `json:"prior_sessions"`
		HandleExpected map[string]struct {
			SessionsSeen       int  `json:"sessions_seen"`
			FirstStream        int  `json:"first_stream"`
			LastStream         int  `json:"last_stream"`
			SessionsSinceFirst int  `json:"sessions_since_first"`
			TenureDays         int  `json:"tenure_days"`
			Streak             int  `json:"streak"`
			LongestGapSessions int  `json:"longest_gap_sessions"`
			GapSessions        int  `json:"gap_sessions"`
			GapDays            int  `json:"gap_days"`
			ReturnedAfterGap   bool `json:"returned_after_gap"`
			FirstTimeSpeaker   bool `json:"first_time_speaker"`
		} `json:"handles"`
	} `json:"targets"`
}

// TestDeriveSignalsMatchesCorpusExpectations is the hand-checkable one. Every
// number in expected_signals.json can be read off the persona rules in
// testdata/gen/make_history.py with a pen.
func TestDeriveSignalsMatchesCorpusExpectations(t *testing.T) {
	c := loadHistoryCorpus(t)

	var want expectedSignals
	readJSONFixture(t, filepath.Join(historyDir, "expected_signals.json"), &want)

	if want.Corpus.ReturnGapSessions != ReturnGapSessions {
		t.Fatalf("corpus was generated with return gap %d, this build uses %d",
			want.Corpus.ReturnGapSessions, ReturnGapSessions)
	}
	if want.Corpus.Streams != len(c.streams) {
		t.Fatalf("expectations describe %d streams, corpus has %d", want.Corpus.Streams, len(c.streams))
	}

	for _, target := range want.Targets {
		ts := c.target(target.TargetSession)
		if got := ts.PriorSessions(); got != target.PriorSessions {
			t.Errorf("session %d has %d prior sessions, expectations say %d",
				target.TargetSession, got, target.PriorSessions)
		}

		for handle, w := range target.HandleExpected {
			got := DeriveSignals(c.history(handle), ts, c.messagesIn(handle, target.TargetSession))

			check := func(name string, got, want int) {
				t.Helper()
				if got != want {
					t.Errorf("session %d, %s: %s = %d, want %d", target.TargetSession, handle, name, got, want)
				}
			}
			check("SessionsSeen", got.SessionsSeen, w.SessionsSeen)
			check("FirstSeen", got.FirstSeen, w.FirstStream)
			check("LastSeen", got.LastSeen, w.LastStream)
			check("SessionsSinceFirst", got.SessionsSinceFirst, w.SessionsSinceFirst)
			check("TenureDays", got.TenureDays, w.TenureDays)
			check("Streak", got.Streak, w.Streak)
			check("LongestGapSessions", got.LongestGapSessions, w.LongestGapSessions)
			check("GapSessions", got.GapSessions, w.GapSessions)
			check("GapDays", got.GapDays, w.GapDays)

			if got.ReturnedAfterGap != w.ReturnedAfterGap {
				t.Errorf("session %d, %s: ReturnedAfterGap = %v, want %v",
					target.TargetSession, handle, got.ReturnedAfterGap, w.ReturnedAfterGap)
			}
			if got.FirstTimeSpeaker != w.FirstTimeSpeaker {
				t.Errorf("session %d, %s: FirstTimeSpeaker = %v, want %v",
					target.TargetSession, handle, got.FirstTimeSpeaker, w.FirstTimeSpeaker)
			}
		}
	}
}

// TestDeriveSignalsIgnoresTheFuture is the property that makes a recap
// permanent. Scoring session k from the whole 50-stream corpus must be
// identical to scoring it from a corpus that stops at k, or regenerating an old
// recap would silently rewrite it.
func TestDeriveSignalsIgnoresTheFuture(t *testing.T) {
	c := loadHistoryCorpus(t)

	for _, k := range []int{1, 2, 5, 12, 13, 45, 46, 50} {
		ts := c.target(k)
		for _, handle := range []string{"kai", "mira", "steady", "ghost", "dev_null", "newvoice", "oncer_001"} {
			full := c.history(handle)

			truncated := HandleHistory{Handle: handle}
			for _, a := range full.Sessions {
				if a.SessionOrdinal < k {
					truncated.Sessions = append(truncated.Sessions, a)
				}
			}

			n := c.messagesIn(handle, k)
			if DeriveSignals(full, ts, n) != DeriveSignals(truncated, ts, n) {
				t.Errorf("session %d, %s: signals differ between the full corpus and one truncated at %d\nfull:      %+v\ntruncated: %+v",
					k, handle, k, DeriveSignals(full, ts, n), DeriveSignals(truncated, ts, n))
			}
		}
	}
}

// TestDeriveSignalsDoesNotMutateInput guards the purity claim. The corpus hands
// the same slice to every call, so a sort in place would corrupt every later
// derivation in a way that only shows up as a flaky ordering.
func TestDeriveSignalsDoesNotMutateInput(t *testing.T) {
	in := HandleHistory{Handle: "kai", Sessions: []Attendance{
		{SessionOrdinal: 9, Date: day(9), MessageCount: 1},
		{SessionOrdinal: 2, Date: day(2), MessageCount: 4},
		{SessionOrdinal: 5, Date: day(5), MessageCount: 2},
	}}
	before := append([]Attendance(nil), in.Sessions...)

	DeriveSignals(in, TargetSession{Ordinal: 10, Date: day(10)}, 3)

	for i := range before {
		if in.Sessions[i] != before[i] {
			t.Fatalf("DeriveSignals reordered its input: %+v", in.Sessions)
		}
	}
}

func TestDeriveSignalsUnsortedHistory(t *testing.T) {
	unsorted := HandleHistory{Handle: "kai", Sessions: []Attendance{
		{SessionOrdinal: 9, Date: day(9), MessageCount: 1},
		{SessionOrdinal: 2, Date: day(2), MessageCount: 4},
		{SessionOrdinal: 5, Date: day(5), MessageCount: 2},
	}}
	sorted := HandleHistory{Handle: "kai", Sessions: []Attendance{
		{SessionOrdinal: 2, Date: day(2), MessageCount: 4},
		{SessionOrdinal: 5, Date: day(5), MessageCount: 2},
		{SessionOrdinal: 9, Date: day(9), MessageCount: 1},
	}}
	target := TargetSession{Ordinal: 10, Date: day(10)}

	if DeriveSignals(unsorted, target, 3) != DeriveSignals(sorted, target, 3) {
		t.Error("attendance order changed the derived signals")
	}
}

// TestDeriveSignalsFoldsRepeatedSessions covers a stream captured by two runs,
// which produces two presence rows for one session. Attendance is per session,
// so it must count once — otherwise a reconnect would inflate a regular's
// streak and their loyalty rate above 1.
func TestDeriveSignalsFoldsRepeatedSessions(t *testing.T) {
	h := HandleHistory{Handle: "kai", Sessions: []Attendance{
		{SessionOrdinal: 1, Date: day(1), MessageCount: 3},
		{SessionOrdinal: 1, Date: day(1), MessageCount: 2},
		{SessionOrdinal: 2, Date: day(2), MessageCount: 1},
	}}
	got := DeriveSignals(h, TargetSession{Ordinal: 3, Date: day(3)}, 1)

	if got.SessionsSeen != 3 {
		t.Errorf("SessionsSeen = %d, want 3 — two capture runs over one stream are one attendance", got.SessionsSeen)
	}
	if got.MessagesPrior != 6 {
		t.Errorf("MessagesPrior = %d, want 6", got.MessagesPrior)
	}
	if got.LoyaltyRate != 1 {
		t.Errorf("LoyaltyRate = %v, want 1", got.LoyaltyRate)
	}
}

func TestDeriveSignalsFirstTimeSpeaker(t *testing.T) {
	got := DeriveSignals(HandleHistory{Handle: "newvoice"}, TargetSession{Ordinal: 50, Date: day(50)}, 1)

	if !got.FirstTimeSpeaker {
		t.Error("FirstTimeSpeaker = false for a handle with no history at all")
	}
	if got.SessionsSeen != 1 {
		t.Errorf("SessionsSeen = %d, want 1", got.SessionsSeen)
	}
	if got.FirstSeen != 0 || got.LastSeen != 0 {
		t.Errorf("FirstSeen/LastSeen = %d/%d, want 0/0 — both are strictly earlier than tonight", got.FirstSeen, got.LastSeen)
	}
	// One of one is arithmetically true and evidentially worthless. Rewarding
	// it would double-count with FirstTimeSpeaker.
	if got.LoyaltyRate != 0 {
		t.Errorf("LoyaltyRate = %v, want 0 for a handle with no prior attendance", got.LoyaltyRate)
	}
	if got.ReturnedAfterGap {
		t.Error("ReturnedAfterGap = true for someone who has never been here")
	}
}

// TestDeriveSignalsAbsentTonight covers the case the "who came back" section
// depends on getting right: a handle in the history who did not speak tonight
// is not returning, however long their gap.
func TestDeriveSignalsAbsentTonight(t *testing.T) {
	h := HandleHistory{Handle: "mira", Sessions: []Attendance{
		{SessionOrdinal: 1, Date: day(1), MessageCount: 2},
	}}
	got := DeriveSignals(h, TargetSession{Ordinal: 40, Date: day(40)}, 0)

	if got.ReturnedAfterGap {
		t.Error("ReturnedAfterGap = true for someone who was not here tonight")
	}
	if got.FirstTimeSpeaker {
		t.Error("FirstTimeSpeaker = true for someone who was not here tonight")
	}
	if got.SessionsSeen != 1 {
		t.Errorf("SessionsSeen = %d, want 1 — tonight must not be counted", got.SessionsSeen)
	}
}

// TestReturnGapBoundary pins the threshold from both sides. Below it a week off
// is a week off; at it, coming back is worth saying out loud.
func TestReturnGapBoundary(t *testing.T) {
	for _, tc := range []struct {
		lastSeen int
		want     bool
	}{
		{lastSeen: 9, want: false}, // missed 0
		{lastSeen: 7, want: false}, // missed 2
		{lastSeen: 6, want: false}, // missed 3, just under
		{lastSeen: 5, want: true},  // missed 4, exactly at
		{lastSeen: 1, want: true},  // missed 8
	} {
		h := HandleHistory{Handle: "x", Sessions: []Attendance{
			{SessionOrdinal: tc.lastSeen, Date: day(tc.lastSeen), MessageCount: 1},
		}}
		got := DeriveSignals(h, TargetSession{Ordinal: 10, Date: day(10)}, 1)
		if got.ReturnedAfterGap != tc.want {
			t.Errorf("last seen at %d (missed %d): ReturnedAfterGap = %v, want %v",
				tc.lastSeen, got.GapSessions, got.ReturnedAfterGap, tc.want)
		}
	}
}

func TestTierFor(t *testing.T) {
	for _, tc := range []struct {
		prior int
		want  CorpusTier
	}{
		{0, TierNone}, {1, TierNone},
		{2, TierEmerging}, {4, TierEmerging},
		{5, TierUsable}, {11, TierUsable},
		{12, TierMature}, {500, TierMature},
	} {
		if got := TierFor(tc.prior); got != tc.want {
			t.Errorf("TierFor(%d) = %v, want %v", tc.prior, got, tc.want)
		}
	}
}

func TestAllowsSection(t *testing.T) {
	for _, tc := range []struct {
		tier    CorpusTier
		section Section
		want    bool
	}{
		{TierNone, SectionWhoCameBack, false},
		{TierNone, SectionNewVoices, false},
		{TierNone, SectionStreaks, false},
		{TierNone, SectionGapInMonths, false},

		{TierEmerging, SectionWhoCameBack, true},
		{TierEmerging, SectionNewVoices, true},
		{TierEmerging, SectionStreaks, false},
		{TierEmerging, SectionGapInMonths, false},

		{TierUsable, SectionStreaks, true},
		{TierUsable, SectionGapInMonths, false},

		{TierMature, SectionStreaks, true},
		{TierMature, SectionGapInMonths, true},

		// An unrecognised section is not a section we can vouch for.
		{TierMature, Section("peak_moment"), false},
	} {
		if got := AllowsSection(tc.tier, tc.section); got != tc.want {
			t.Errorf("AllowsSection(%v, %q) = %v, want %v", tc.tier, tc.section, got, tc.want)
		}
	}
}

// day builds a session date for hand-built histories. Weekly, matching the
// corpus, so tenure and gap arithmetic reads in whole weeks.
func day(ordinal int) time.Time {
	return time.Date(2026, 1, 4, 19, 30, 0, 0, time.UTC).AddDate(0, 0, 7*(ordinal-1))
}
