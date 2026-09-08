package web

import (
	"fmt"
	"html/template"
	"math"
	"strconv"
	"strings"

	assets "github.com/gurpreetsingh/afterglow/web"
)

// Palette is one colour scheme for the page.
//
// The colours live in Go rather than only in the stylesheet so that a unit test
// can compute their contrast ratios: "screenshot-legible" is the page's
// acceptance criterion, and a number a test can check is worth more than a
// designer's eye. The CSS custom properties are generated from these values, so
// the tested colours and the rendered colours cannot drift apart.
type Palette struct {
	Name string

	Background string // page background
	Surface    string // reserved for raised blocks; still must carry body text
	Foreground string // body text
	Muted      string // secondary text: standing, stats labels, footer
	Accent     string // section labels
	Rule       string // hairlines only, never text
}

// LightPalette is the default. It is the default because it is what screenshots
// better: a light card keeps its contrast when a social client re-encodes it and
// when it is viewed as a thumbnail, and dark screenshots pasted into light
// timelines read as a hole in the page.
var LightPalette = Palette{
	Name:       "light",
	Background: "#fffdf8",
	Surface:    "#f6f1e7",
	Foreground: "#17140f",
	Muted:      "#4a4034",
	Accent:     "#7a2e0a",
	Rule:       "#e3dac8",
}

// DarkPalette is served only to readers who asked for it via
// prefers-color-scheme. Nothing selects it server-side.
var DarkPalette = Palette{
	Name:       "dark",
	Background: "#12100d",
	Surface:    "#1c1915",
	Foreground: "#f5f0e6",
	Muted:      "#cbbfa9",
	Accent:     "#f0b46a",
	Rule:       "#332e26",
}

// textColours are the colours that carry text, i.e. the ones a contrast test
// has to hold to 7:1. Rule is excluded on purpose: it draws hairlines and is
// never read.
func (p Palette) textColours() map[string]string {
	return map[string]string{
		"foreground": p.Foreground,
		"muted":      p.Muted,
		"accent":     p.Accent,
	}
}

// backgrounds are the surfaces text can land on.
func (p Palette) backgrounds() map[string]string {
	return map[string]string{
		"background": p.Background,
		"surface":    p.Surface,
	}
}

// customProperties renders the palette as a CSS variable block.
func (p Palette) customProperties() string {
	return fmt.Sprintf("--bg:%s;--surface:%s;--fg:%s;--muted:%s;--accent:%s;--rule:%s;",
		p.Background, p.Surface, p.Foreground, p.Muted, p.Accent, p.Rule)
}

// baseCSS is the static stylesheet, read once at startup. A parse-time failure
// here is a broken build, not a runtime condition, so it panics like
// template.Must does.
var baseCSS = mustReadBaseCSS()

func mustReadBaseCSS() string {
	b, err := assets.FS.ReadFile("static/recap.css")
	if err != nil {
		panic("web: reading static/recap.css: " + err.Error())
	}
	return string(b)
}

// styleSheet is the complete stylesheet, inlined into <head>.
//
// Inlined rather than linked because the page must be one paint: a separate
// stylesheet is a second request that a screenshot can beat, and it needs
// cache-busting that a page with a private, must-revalidate policy should not
// have to think about.
func styleSheet() template.CSS {
	var b strings.Builder
	b.WriteString(":root{color-scheme:light dark;")
	b.WriteString(LightPalette.customProperties())
	b.WriteString("}\n@media (prefers-color-scheme: dark){:root{")
	b.WriteString(DarkPalette.customProperties())
	b.WriteString("}}\n")
	b.WriteString(baseCSS)
	return template.CSS(b.String())
}

// contrastRatio is the WCAG 2.x contrast ratio between two "#rrggbb" colours,
// from 1 (identical) to 21 (black on white). The page holds itself to 7, which
// is WCAG AAA for body text, because the page is read as a screenshot on a phone
// in bad light as often as in a browser.
func contrastRatio(a, b string) (float64, error) {
	la, err := relativeLuminance(a)
	if err != nil {
		return 0, err
	}
	lb, err := relativeLuminance(b)
	if err != nil {
		return 0, err
	}
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05), nil
}

// relativeLuminance implements the WCAG definition for an "#rrggbb" colour.
func relativeLuminance(hex string) (float64, error) {
	r, g, b, err := parseHexColour(hex)
	if err != nil {
		return 0, err
	}
	return 0.2126*linearise(r) + 0.7152*linearise(g) + 0.0722*linearise(b), nil
}

func linearise(channel float64) float64 {
	if channel <= 0.04045 {
		return channel / 12.92
	}
	return math.Pow((channel+0.055)/1.055, 2.4)
}

func parseHexColour(hex string) (r, g, b float64, err error) {
	if len(hex) != 7 || hex[0] != '#' {
		return 0, 0, 0, fmt.Errorf("web: %q is not an #rrggbb colour", hex)
	}
	v, err := strconv.ParseUint(hex[1:], 16, 32)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("web: %q is not an #rrggbb colour: %w", hex, err)
	}
	return float64((v>>16)&0xff) / 255, float64((v>>8)&0xff) / 255, float64(v&0xff) / 255, nil
}
