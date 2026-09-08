package recap

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/gurpreetsingh/afterglow/internal/ingest"
)

// TestHardDropsMatchFixture drives S3 from testdata/prefilter/hard_drops.json.
// The empty expectations in that file matter more than the full ones: they are
// the messages a blunt filter must not eat.
func TestHardDropsMatchFixture(t *testing.T) {
	var doc struct {
		StreamerKey string `json:"streamer_key"`
		Cases       []struct {
			Name   string     `json:"name"`
			Handle string     `json:"handle"`
			Text   string     `json:"text"`
			Repeat int        `json:"repeat"`
			Expect DropReason `json:"expect"`
		} `json:"cases"`
	}
	readJSONFixture(t, filepath.Join(prefilterDir, "hard_drops.json"), &doc)
	if len(doc.Cases) == 0 {
		t.Fatal("hard_drops.json has no cases")
	}
	if doc.StreamerKey == "" {
		t.Fatal("hard_drops.json names no streamer; the mention rule would be untested")
	}

	facts := SessionFacts{StreamerKey: doc.StreamerKey}
	cfg := DefaultConfig()

	for _, c := range doc.Cases {
		t.Run(c.Name, func(t *testing.T) {
			text := c.Text
			if c.Repeat > 1 {
				text = strings.Repeat(c.Text, c.Repeat)
			}
			cand := Candidate{
				MessageID: 1,
				Handle:    c.Handle,
				AuthorKey: ingest.AuthorKey(c.Handle),
				Text:      text,
				EchoCount: 1,
			}
			cand.Norm = Normalize(cand.Text)

			reason, dropped := hardDropReason(cand, facts, cfg)
			switch {
			case c.Expect == "" && dropped:
				t.Errorf("%q was dropped for %s; it must survive S3", text, reason)
			case c.Expect != "" && !dropped:
				t.Errorf("%q survived; want it dropped for %s", text, c.Expect)
			case c.Expect != "" && reason != c.Expect:
				t.Errorf("%q dropped for %s, want %s", text, reason, c.Expect)
			}
		})
	}
}

// TestPerChannelListsOnlyExtend pins the calibration rule: a channel may add a
// bot or a term, and may never remove one. An operator config that could shrink
// the deny list is one bad JSON edit away from surfacing hate to a streamer.
func TestPerChannelListsOnlyExtend(t *testing.T) {
	cfg := DefaultConfig()
	cfg.ExtraBotHandles = []string{"RoomKeeper"}
	cfg.ExtraDenyTerms = []string{"BadWordHere"}

	facts := SessionFacts{StreamerKey: "anaya"}
	extended := Candidate{Handle: "RoomKeeper", AuthorKey: "roomkeeper", Text: "welcome", Norm: "welcome"}
	if reason, dropped := hardDropReason(extended, facts, cfg); !dropped || reason != ReasonBotHandle {
		t.Errorf("a channel's extra bot survived: dropped=%v reason=%s", dropped, reason)
	}

	term := Candidate{Handle: "x", AuthorKey: "x", Text: "badwordhere", Norm: "badwordhere"}
	if reason, dropped := hardDropReason(term, facts, cfg); !dropped || reason != ReasonDenyTerm {
		t.Errorf("a channel's extra deny term survived: dropped=%v reason=%s", dropped, reason)
	}

	// The built-in list is not reachable from config at all, so it cannot be
	// emptied by one.
	builtin := Candidate{Handle: "y", AuthorKey: "y", Text: "n1gg3r", EchoCount: 1}
	builtin.Norm = Normalize(builtin.Text)
	if _, dropped := hardDropReason(builtin, facts, DefaultConfig()); !dropped {
		t.Error("the built-in deny list did not fire on default config")
	}
}

// TestMentionsFoldLikeIdentities: an invisible character must not turn a
// mention of another viewer into a mention of nobody.
func TestMentionsFoldLikeIdentities(t *testing.T) {
	cases := []struct {
		text string
		want bool
	}{
		{"@anaya you were great", false},
		{"@ANAYA you were great", false},
		{"@anaya, thank you", false},
		{"@mira.hh nobody asked", true},
		{"@mira​.hh nobody asked", true},
		{"tell @tobi_09 to stop", true},
		{"no mention at all", false},
		{"a dangling thing@ is not a mention", false},
	}
	for _, c := range cases {
		if got := mentionsThirdParty(c.text, "anaya"); got != c.want {
			t.Errorf("mentionsThirdParty(%q) = %v, want %v", c.text, got, c.want)
		}
	}
}
