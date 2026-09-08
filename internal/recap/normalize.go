package recap

import (
	"strings"
	"unicode"
)

// Normalize computes a message's comparison key: Candidate.Norm.
//
// It is NON-DESTRUCTIVE in the sense that matters — the input string is not
// touched and the result is stored beside the original, never over it. Norm
// exists so that "LETS GOOOOO", "lets goooo" and "LETS GOOOO" are recognisably
// one hype wave. It is never rendered and never quoted.
//
// The folding, in order:
//
//	strip zero-width, bidi and other invisible format characters
//	map fullwidth Latin onto ASCII
//	lowercase
//	collapse runs of three or more identical characters to two
//	collapse whitespace runs to one space, and trim
//
// This is NFKC-like rather than NFKC. Real NFKC would mean taking a direct
// dependency on golang.org/x/text for a table this does not need: the only
// compatibility mappings that show up in chat are fullwidth Latin (from CJK
// input methods, which this platform's audience uses) and the invisibles that
// an adversary uses to slip a filter. Combining marks are deliberately left
// alone — "café" and "cafe" stay different strings, because NFKC does not merge
// them either and dedupe does not need them merged.
//
// The run collapse stops at two rather than one so that a real doubled letter
// survives: "well" must not become "wel".
func Normalize(text string) string {
	var b strings.Builder
	b.Grow(len(text))

	var prev rune
	runLen := 0
	lastWasSpace := true // leading whitespace is dropped, so start "in" a space run

	for _, r := range text {
		switch {
		case unicode.Is(unicode.Cf, r) || r == 0xFEFF:
			// Zero-width joiners, bidi overrides, BOM. Invisible on the page,
			// so they must not make one sentence look like two.
			continue
		case r >= 0xFF01 && r <= 0xFF5E:
			r -= 0xFEE0 // fullwidth Latin block, fixed offset onto ASCII
		case r == 0x3000:
			r = ' ' // ideographic space
		}

		r = unicode.ToLower(r)

		if unicode.IsSpace(r) {
			if !lastWasSpace {
				b.WriteRune(' ')
				lastWasSpace = true
			}
			prev, runLen = 0, 0
			continue
		}
		lastWasSpace = false

		if r == prev {
			runLen++
			if runLen > 2 {
				continue
			}
		} else {
			prev, runLen = r, 1
		}
		b.WriteRune(r)
	}

	return strings.TrimRight(b.String(), " ")
}
