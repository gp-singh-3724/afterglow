package recap

import (
	"path/filepath"
	"testing"
)

// TestNormalizeMatchesFixture holds Norm to the committed expectations rather
// than to whatever the code currently does. Norm decides what counts as the
// same message, so a quiet change to it quietly changes which messages collapse.
func TestNormalizeMatchesFixture(t *testing.T) {
	var doc struct {
		Cases []struct {
			Name string `json:"name"`
			In   string `json:"in"`
			Out  string `json:"out"`
		} `json:"cases"`
	}
	readJSONFixture(t, filepath.Join(prefilterDir, "normalize.json"), &doc)
	if len(doc.Cases) == 0 {
		t.Fatal("normalize.json has no cases")
	}

	for _, c := range doc.Cases {
		t.Run(c.Name, func(t *testing.T) {
			if got := Normalize(c.In); got != c.Out {
				t.Errorf("Normalize(%q) = %q, want %q", c.In, got, c.Out)
			}
		})
	}
}

// TestNormalizeLeavesTheOriginalAlone is the non-destructive half of S2. The
// comparison key is derived; the viewer's bytes are not touched to make it.
func TestNormalizeLeavesTheOriginalAlone(t *testing.T) {
	cs := []Candidate{
		{MessageID: 1, Text: "LETS GOOOOO"},
		{MessageID: 2, Text: "  トップ  "},
	}
	before := []string{cs[0].Text, cs[1].Text}

	kept, drops := stageNormalize(cs, SessionFacts{}, DefaultConfig())
	if len(drops) != 0 {
		t.Fatalf("normalisation dropped %d messages; it must only compute", len(drops))
	}
	for i, c := range kept {
		if c.Text != before[i] {
			t.Errorf("text changed: %q -> %q", before[i], c.Text)
		}
		if c.Norm == "" {
			t.Errorf("message %d got no comparison key", c.MessageID)
		}
	}
}

// TestNormalizeIsIdempotent: folding an already-folded string must be a no-op,
// or two passes over the same log would disagree about what is a duplicate.
func TestNormalizeIsIdempotent(t *testing.T) {
	for _, in := range []string{
		"LETS GOOOOO", "  spaced   out  ", "yes!!!!!", "ＫＡＩ", "❤️ u", "café", "今天的直播很棒",
	} {
		once := Normalize(in)
		if twice := Normalize(once); twice != once {
			t.Errorf("Normalize(%q) = %q, then %q", in, once, twice)
		}
	}
}
