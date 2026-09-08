package web

import "testing"

// TestPaletteContrast is why the palette lives in Go. Every colour that carries
// text is held to WCAG AAA against every surface it can land on.
func TestPaletteContrast(t *testing.T) {
	for _, p := range []Palette{LightPalette, DarkPalette} {
		t.Run(p.Name, func(t *testing.T) {
			for fgName, fg := range p.textColours() {
				for bgName, bg := range p.backgrounds() {
					ratio, err := contrastRatio(fg, bg)
					if err != nil {
						t.Fatalf("%s on %s: %v", fgName, bgName, err)
					}
					if ratio < requiredContrastRatio {
						t.Errorf("%s (%s) on %s (%s) is %.2f:1, want at least %.0f:1",
							fgName, fg, bgName, bg, ratio, requiredContrastRatio)
					}
					t.Logf("%s on %s: %.2f:1", fgName, bgName, ratio)
				}
			}
		})
	}
}

func TestContrastRatio(t *testing.T) {
	cases := []struct {
		a, b string
		want float64
	}{
		{"#000000", "#ffffff", 21},
		{"#ffffff", "#ffffff", 1},
		{"#ffffff", "#000000", 21}, // order must not matter
		{"#777777", "#ffffff", 4.48},
	}
	for _, c := range cases {
		got, err := contrastRatio(c.a, c.b)
		if err != nil {
			t.Fatalf("contrastRatio(%s, %s): %v", c.a, c.b, err)
		}
		if diff := got - c.want; diff > 0.01 || diff < -0.01 {
			t.Errorf("contrastRatio(%s, %s) = %.3f, want %.2f", c.a, c.b, got, c.want)
		}
	}
}

func TestParseHexColourRejectsJunk(t *testing.T) {
	for _, bad := range []string{"", "#fff", "fffdf8", "#gggggg", "#fffdf80"} {
		if _, err := relativeLuminance(bad); err == nil {
			t.Errorf("relativeLuminance(%q) accepted a non-colour", bad)
		}
	}
}
