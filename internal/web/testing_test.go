package web

import (
	"crypto/sha256"
	"encoding/json"
	"testing"
	"time"

	"github.com/gurpreetsingh/afterglow/internal/store"
)

// The fixture is a hand-built store.RecapPage rather than anything loaded from
// Postgres: every test in this package has to run offline, and the page shape is
// the contract between the store and the template, not a database detail.

// Awkward on purpose. Every one of these strings contains something a renderer
// might be tempted to tidy -- markup, an ampersand, quote characters, trailing
// whitespace, a newline, non-Latin script, an emoji -- and the byte-identity
// test exists to prove none of it is tidied.
const (
	textMOTN  = "i've been here every sunday since march, don't stop <3"
	textWall1 = "okay that was actually perfect "
	textWall2 = "R&D on that combo paid off — 100% worth it"
	textWall3 = "你今天真的很棒 🎉"
	textWall4 = "chat said <script>alert(1)</script> and you just laughed"
	textWall5 = "line one\nline two"
	textPeak  = "GOOOO"
	textTurn  = "there it is"
)

func sha(s string) []byte {
	sum := sha256.Sum256([]byte(s))
	return sum[:]
}

// Every fixture quote carries the "safe" verdict the generator would have
// stored for it. It is load-bearing rather than decoration: degradeQuotes will
// only promote a safe quote into the message-of-the-night slot, so a fixture
// with no verdicts would make the promotion tests pass for the wrong reason.
func quote(id int64, slot string, rank int, handle, key, text, standing string) store.RecapQuote {
	return store.RecapQuote{
		ID:             id * 10,
		RecapID:        1,
		MessageID:      id,
		Slot:           slot,
		Rank:           rank,
		AuthorHandle:   handle,
		AuthorKey:      key,
		Text:           text,
		TextSHA256:     sha(text),
		SentAt:         time.Date(2026, 9, 8, 20, 14, 0, 0, time.UTC),
		Standing:       standing,
		HostileVerdict: "safe",
	}
}

// withVerdict rewrites one quote's hostile-read verdict, which is how a test
// puts a wall-only quote on the wall.
func withVerdict(page store.RecapPage, messageID int64, verdict string) store.RecapPage {
	quotes := make([]store.RecapQuote, len(page.Quotes))
	copy(quotes, page.Quotes)
	for i := range quotes {
		if quotes[i].MessageID == messageID {
			quotes[i].HostileVerdict = verdict
		}
	}
	page.Quotes = quotes
	return page
}

type fixtureStats struct {
	TimingQuality      string           `json:"timing_quality"`
	UniqueChatters     int              `json:"unique_chatters"`
	DurationMinutes    int              `json:"duration_minutes"`
	ReturningChatters  int              `json:"returning_chatters"`
	LastStreamChatters int              `json:"last_stream_chatters"`
	CameBack           []map[string]any `json:"came_back"`
	NewVoices          []map[string]any `json:"new_voices"`
	Streaks            []map[string]any `json:"streaks"`
	Peak               map[string]any   `json:"peak,omitempty"`
	Turn               map[string]any   `json:"turn,omitempty"`
}

func defaultStats() fixtureStats {
	return fixtureStats{
		TimingQuality:      "exact",
		UniqueChatters:     68,
		DurationMinutes:    202,
		ReturningChatters:  41,
		LastStreamChatters: 59,
		CameBack:           []map[string]any{{"handle": "mira.hh", "author_key": "mira.hh", "away_days": 128}},
		NewVoices:          []map[string]any{{"handle": "tobi_09", "author_key": "tobi_09"}},
		Streaks:            []map[string]any{{"handle": "kai_wr", "author_key": "kai_wr", "attended": 47, "of": 50}},
		Peak:               map[string]any{"at": "2026-09-08T20:31:00Z", "messages_per_minute": 92},
		Turn:               map[string]any{"at": "2026-09-08T21:05:00Z", "messages_per_minute": 74},
	}
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshalling fixture stats: %v", err)
	}
	return b
}

// fixturePage is a complete, healthy recap: every section populated.
func fixturePage(t *testing.T, stats fixtureStats) store.RecapPage {
	t.Helper()
	return store.RecapPage{
		Recap: store.Recap{
			ID:         1,
			ChannelID:  1,
			SessionID:  1,
			LocalDate:  time.Date(2026, 9, 8, 0, 0, 0, 0, time.UTC),
			Ordinal:    1,
			State:      "ready",
			Visibility: "unlisted",
			Stats:      mustJSON(t, stats),
		},
		Channel: store.Channel{
			ID:          1,
			Platform:    "bmiss",
			DisplayName: "anaya",
			Slug:        "anaya",
			Timezone:    "Asia/Kolkata",
		},
		Quotes: []store.RecapQuote{
			quote(101, "message_of_the_night", 1, "kai_wr", "kai_wr", textMOTN, "here for 47 of your last 50"),
			quote(102, "wall", 1, "mira.hh", "mira.hh", textWall1, "back after 4 months"),
			quote(103, "wall", 2, "sam", "sam", textWall2, "regular"),
			quote(104, "wall", 3, "lin", "lin", textWall3, "first time in chat"),
			quote(105, "wall", 4, "dee", "dee", textWall4, ""),
			quote(106, "wall", 5, "ori", "ori", textWall5, "regular"),
			quote(107, "peak", 1, "jo", "jo", textPeak, "regular"),
			quote(108, "turn", 1, "ash", "ash", textTurn, "regular"),
		},
	}
}

// nobodyOptedOut is the opt-out check for the happy path.
func nobodyOptedOut(string) (bool, error) { return false, nil }

func optedOut(keys ...string) OptOutFunc {
	set := map[string]bool{}
	for _, k := range keys {
		set[k] = true
	}
	return func(key string) (bool, error) { return set[key], nil }
}

// buildOrFail runs BuildView and fails on any error or any dropped quote. A
// drop means the store's own guard let something through, so in a test it is a
// failure rather than a degradation.
func buildOrFail(t *testing.T, page store.RecapPage, isOptedOut OptOutFunc) RecapView {
	t.Helper()
	v, dropped, err := BuildView(page, isOptedOut)
	if err != nil {
		t.Fatalf("BuildView: %v", err)
	}
	if len(dropped) != 0 {
		t.Fatalf("BuildView dropped quotes it should have rendered: %+v", dropped)
	}
	return v
}

func renderOrFail(t *testing.T, v RecapView) string {
	t.Helper()
	body, err := RenderRecap(v)
	if err != nil {
		t.Fatalf("RenderRecap: %v", err)
	}
	return string(body)
}
