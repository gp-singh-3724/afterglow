package recap

import (
	"strings"
	"unicode"
)

// alphabeticTokens counts the whitespace-separated tokens of a normalised
// string that contain at least one letter.
//
// This is how "emote-only" is decided, and it is decided by counting letters
// rather than by removing emoji from a codepoint table. The two are the same
// answer — no emoji is a letter in any Unicode category — and the letter test
// cannot rot when Unicode adds another emoji block, which a hand-maintained
// table does with every release.
//
// Letters, not letters-and-digits: "777" and "99999" are hype spam in every
// room. CJK, Arabic and Cyrillic are letters, so "今天的直播很棒" counts as one
// token and survives; an emote-only parse failure and a genuine emote-only
// message both come out as zero.
func alphabeticTokens(norm string) int {
	n := 0
	for _, tok := range strings.Fields(norm) {
		if strings.IndexFunc(tok, unicode.IsLetter) >= 0 {
			n++
		}
	}
	return n
}

// isEmoteOnly reports whether a message carries no words at all.
//
// An empty Text with a non-empty inline list is a legitimate emote-only
// message, not a parse failure, and it drops here as noise. The guard that
// matters is the other direction: "ily" and "❤️ u" contain a letter, so they
// survive. Forty identical hype emotes are not forty compliments, but three
// letters can be the warmest thing said all night.
func isEmoteOnly(norm string) bool {
	return alphabeticTokens(norm) == 0
}
