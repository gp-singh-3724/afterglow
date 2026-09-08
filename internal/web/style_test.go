package web

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// Screenshot-legibility is the page's acceptance criterion, so these are the
// assertions that turn it from taste into a number that fails a build.

// minimumFontSizePx is the floor for every piece of text on the page, footer
// included. Below this a phone screenshot reposted at thumbnail size stops being
// readable, and an unreadable recap is not shared.
const minimumFontSizePx = 15

// requiredContrastRatio is WCAG AAA for body text. The page is read as a
// screenshot on a phone in bad light as often as in a browser, so AA is not
// enough.
const requiredContrastRatio = 7.0

// maximumStylesheetBytes keeps the inlined <style> from paying for itself twice
// over. Inlining removes a request; a bloated inline stylesheet gives it back.
const maximumStylesheetBytes = 5 * 1024

func TestStylesheetFitsInTheHead(t *testing.T) {
	got := len(string(styleSheet()))
	if got > maximumStylesheetBytes {
		t.Errorf("inlined stylesheet is %d bytes, over the %d-byte budget", got, maximumStylesheetBytes)
	}
	t.Logf("inlined stylesheet is %d bytes of %d", got, maximumStylesheetBytes)
}

var fontSizeDecl = regexp.MustCompile(`font-size:\s*([^;}]+)`)
var pxValue = regexp.MustCompile(`(\d+(?:\.\d+)?)px`)

// TestNoTypeIsSmallerThanTheFloor walks every font-size in the stylesheet,
// including the ones inside clamp().
func TestNoTypeIsSmallerThanTheFloor(t *testing.T) {
	css := string(styleSheet())
	decls := fontSizeDecl.FindAllStringSubmatch(css, -1)
	if len(decls) == 0 {
		t.Fatal("stylesheet declares no font sizes at all")
	}
	for _, d := range decls {
		value := strings.TrimSpace(d[1])
		for _, m := range pxValue.FindAllStringSubmatch(value, -1) {
			px, err := strconv.ParseFloat(m[1], 64)
			if err != nil {
				t.Fatalf("font-size %q: %v", value, err)
			}
			if px < minimumFontSizePx {
				t.Errorf("font-size %q contains %gpx, below the %dpx floor", value, px, minimumFontSizePx)
			}
		}
	}
}

func TestKeyTypeSizes(t *testing.T) {
	css := string(styleSheet())
	cases := []struct {
		what string
		want string
	}{
		// The message of the night gets the whole top of the page.
		{"message of the night", "font-size: clamp(28px, 6vw, 44px)"},
		// Wall quotes, at least 20px.
		{"wall quote", "font-size: 20px"},
		// Nothing below 15px, footer included.
		{"footer", "font-size: 15px"},
	}
	for _, c := range cases {
		if !strings.Contains(css, c.want) {
			t.Errorf("stylesheet has no %q rule for the %s", c.want, c.what)
		}
	}
}

func TestPageIsASingleColumnAt720(t *testing.T) {
	css := string(styleSheet())
	if !strings.Contains(css, "max-width: 720px") {
		t.Error("stylesheet does not constrain the page to 720px")
	}
	if !strings.Contains(css, "margin: 0 auto") {
		t.Error("the single column is not centred")
	}
	for _, forbidden := range []string{"grid-template-columns", "column-count", "float:"} {
		if strings.Contains(css, forbidden) {
			t.Errorf("stylesheet uses %q; the page is one column", forbidden)
		}
	}
}

func TestSystemFontsOnly(t *testing.T) {
	css := string(styleSheet())
	if !strings.Contains(css, "-apple-system, BlinkMacSystemFont") {
		t.Error("body does not use the system font stack")
	}
	for _, forbidden := range []string{"@font-face", "@import", "url(", "fonts.googleapis", "fonts.gstatic"} {
		if strings.Contains(css, forbidden) {
			t.Errorf("stylesheet contains %q; a screenshot must not race a font fetch", forbidden)
		}
	}
}

func TestQuoteTextPreservesTheViewersWhitespace(t *testing.T) {
	css := string(styleSheet())
	if strings.Count(css, "white-space: pre-wrap") < 2 {
		t.Error("quote text is not pre-wrap, so a viewer's own spacing would be collapsed")
	}
}

func TestBothColourSchemesArePresent(t *testing.T) {
	css := string(styleSheet())
	if !strings.Contains(css, "@media (prefers-color-scheme: dark)") {
		t.Error("stylesheet has no dark scheme")
	}
	// The default block must be the light palette: light is what screenshots
	// better when pasted into somebody else's timeline.
	dark := strings.Index(css, "@media (prefers-color-scheme: dark)")
	if !strings.Contains(css[:dark], LightPalette.Background) {
		t.Error("the default colour scheme is not the light palette")
	}
	if !strings.Contains(css[dark:], DarkPalette.Background) {
		t.Error("the dark scheme does not use the dark palette")
	}
}
