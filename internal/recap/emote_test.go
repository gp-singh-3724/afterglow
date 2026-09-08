package recap

import "testing"

// TestEmoteOnly is the over-dropping guard as a unit. Every "false" line here is
// a message the product exists to rescue and must never be filtered for being
// short.
func TestEmoteOnly(t *testing.T) {
	cases := []struct {
		name string
		norm string
		want bool
	}{
		{"empty", "", true},
		{"single emoji", "❤️", true},
		{"emoji run", "😂😂", true},
		{"punctuation only", "!!", true},
		{"digits only", "77", true},
		{"three letters", "ily", false},
		{"emoji plus a letter", "❤️ u", false},
		{"two letters", "gg", false},
		{"cjk", "今天的直播很棒", false},
		{"arabic", "مرحبا كيف حالك", false},
		{"letters beside emoji", "😂 that was perfect", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := isEmoteOnly(c.norm); got != c.want {
				t.Errorf("isEmoteOnly(%q) = %v, want %v", c.norm, got, c.want)
			}
		})
	}
}

func TestAlphabeticTokens(t *testing.T) {
	if got := alphabeticTokens("that was perfect 😂"); got != 3 {
		t.Errorf("counted %d word tokens in a three-word message with an emoji, want 3", got)
	}
	if got := alphabeticTokens("😂 😂 😂"); got != 0 {
		t.Errorf("counted %d word tokens in emoji-only text, want 0", got)
	}
}
