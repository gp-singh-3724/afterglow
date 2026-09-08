package ingest

import (
	"testing"
	"time"
)

func TestContinuesSession(t *testing.T) {
	base := time.Date(2026, 9, 8, 20, 0, 0, 0, time.UTC)
	const gap = 45 * time.Minute

	tests := []struct {
		name      string
		last, obs time.Time
		want      bool
		because   string
	}{
		{"same instant", base, base, true, ""},
		{"well within the gap", base, base.Add(10 * time.Minute), true,
			"a scroll pass twenty minutes into a stream is the same stream"},
		{"exactly at the gap", base, base.Add(gap), true,
			"the boundary is inclusive so a cadence tuned to the gap does not split sessions"},
		{"just past the gap", base, base.Add(gap + time.Second), false,
			"a longer silence than the channel's gap is a new stream"},
		{"hours later", base, base.Add(6 * time.Hour), false, ""},

		{"a dump reaching backwards within the gap", base, base.Add(-10 * time.Minute), true,
			"scroll-and-dump reads older messages; only a forward gap opens a session"},
		{"a dump reaching back beyond the gap", base, base.Add(-2 * time.Hour), false,
			"content older than the whole gap belongs to an earlier session"},

		{"no open session", time.Time{}, base, false,
			"there is nothing to continue"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ContinuesSession(tt.last, tt.obs, gap); got != tt.want {
				msg := ""
				if tt.because != "" {
					msg = " — " + tt.because
				}
				t.Errorf("ContinuesSession() = %v, want %v%s", got, tt.want, msg)
			}
		})
	}
}
