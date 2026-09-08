package recap

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

var dedupeBase = time.Date(2026, 9, 8, 20, 0, 0, 0, time.UTC)

// normalized builds a candidate with its comparison key already computed, so a
// dedupe stage can be exercised on its own.
func normalized(id int64, handle, text string, minute int) Candidate {
	c := Candidate{
		MessageID: id,
		Handle:    handle,
		AuthorKey: handle,
		Text:      text,
		SentAt:    dedupeBase.Add(time.Duration(minute) * time.Minute),
		EchoCount: 1,
	}
	c.Norm = Normalize(c.Text)
	return c
}

// TestExactDupesKeepTheEarliest: the first person to say it said it, and the
// rest echoed. Attribution depends on getting this right.
func TestExactDupesKeepTheEarliest(t *testing.T) {
	cs := []Candidate{
		normalized(1, "late", "LETS GOOOOO", 10),
		normalized(2, "first", "lets goooo", 2),
		normalized(3, "middle", "LETS GOOOO", 5),
		normalized(4, "other", "you were great tonight", 3),
	}
	kept, drops := stageExactDupes(cs, SessionFacts{}, DefaultConfig())

	if len(kept) != 2 || len(drops) != 2 {
		t.Fatalf("kept %d and dropped %d, want 2 and 2", len(kept), len(drops))
	}
	var wave Candidate
	for _, c := range kept {
		if c.EchoCount > 1 {
			wave = c
		}
	}
	if wave.Handle != "first" {
		t.Errorf("survivor is %q, want the earliest sender", wave.Handle)
	}
	if wave.Text != "lets goooo" {
		t.Errorf("survivor text %q is not the earliest sender's bytes", wave.Text)
	}
	if wave.EchoCount != 3 {
		t.Errorf("echo count %d, want 3", wave.EchoCount)
	}
	for _, d := range drops {
		if d.Reason != ReasonEcho {
			t.Errorf("drop reason %s, want %s", d.Reason, ReasonEcho)
		}
	}
}

// TestNearDupesMergeSpacingVariants pins the short-message path: "LETSGOOOOO"
// and "LETS GOOOO" are one hype wave, while "ily" and "❤️ u" are two different
// things two people said.
func TestNearDupesMergeSpacingVariants(t *testing.T) {
	cs := []Candidate{
		normalized(1, "a", "LETS GOOOO", 1),
		normalized(2, "b", "LETSGOOOOO", 2),
		normalized(3, "c", "ily", 3),
		normalized(4, "d", "❤️ u", 4),
	}
	kept, drops := stageNearDupes(cs, SessionFacts{}, DefaultConfig())

	if len(kept) != 3 {
		t.Fatalf("kept %d, want 3: the two hype spellings merge, the two short messages do not", len(kept))
	}
	if len(drops) != 1 || drops[0].MessageID != 2 || drops[0].Reason != ReasonNearEcho {
		t.Fatalf("drops = %+v, want message 2 as a near echo", drops)
	}
	for _, c := range kept {
		switch c.MessageID {
		case 1:
			if c.EchoCount != 2 {
				t.Errorf("wave echo count %d, want 2", c.EchoCount)
			}
		case 3, 4:
			if c.EchoCount != 1 {
				t.Errorf("message %d absorbed an echo it should not have", c.MessageID)
			}
		}
	}
}

// TestNearDupesRespectTheThreshold: two messages that merely share a topic are
// two messages. Merging them would silently delete one person's words.
func TestNearDupesRespectTheThreshold(t *testing.T) {
	cs := []Candidate{
		normalized(1, "a", "thank you for tonight it really helped", 1),
		normalized(2, "b", "thank you for nothing at all tonight", 2),
	}
	kept, drops := stageNearDupes(cs, SessionFacts{}, DefaultConfig())
	if len(kept) != 2 || len(drops) != 0 {
		t.Fatalf("kept %d and dropped %d, want both kept", len(kept), len(drops))
	}
}

// sameBlockSentence builds an 18-word sentence with a fixed opening and
// fixed-width filler, so a set of them share a near-dupe block: same first
// shingle, same length bucket.
func sameBlockSentence(filler []string) string {
	return "we love this " + strings.Join(filler, " ")
}

func fillerWords(seed int) []string {
	words := make([]string, 15)
	for i := range words {
		words[i] = fmt.Sprintf("%c%c%c%c", 'a'+rune(seed), 'a'+rune(i), 'b'+rune(i), 'c'+rune(i))
	}
	return words
}

// TestNearDupeComparisonCap pins the cap that keeps this stage from going
// quadratic on a hype block. The cost of the cap is a missed merge, which is
// one extra candidate line — never a wrong quote.
func TestNearDupeComparisonCap(t *testing.T) {
	var cs []Candidate
	for i := 0; i < 4; i++ {
		cs = append(cs, normalized(int64(i+1), fmt.Sprintf("h%d", i), sameBlockSentence(fillerWords(i)), i))
	}
	// A near twin of the last one: one word different out of eighteen.
	twin := fillerWords(3)
	twin[14] = "zzzz"
	cs = append(cs, normalized(5, "twin", sameBlockSentence(twin), 5))

	// They must all land in one block, or the cap is not what is being tested.
	block := blockKey(cs[0].Norm)
	for _, c := range cs {
		if got := blockKey(c.Norm); got != block {
			t.Fatalf("candidate %d is in block %q, not %q", c.MessageID, got, block)
		}
	}

	cfg := DefaultConfig()
	if _, drops := stageNearDupes(cs, SessionFacts{}, cfg); len(drops) != 1 || drops[0].MessageID != 5 {
		t.Fatalf("with the default cap, drops = %+v, want the twin merged", drops)
	}

	// With only two comparisons allowed the twin never reaches its match.
	cfg.NearDupeBlockCompareCap = 2
	if _, drops := stageNearDupes(cs, SessionFacts{}, cfg); len(drops) != 0 {
		t.Fatalf("with a cap of 2, drops = %+v, want none", drops)
	}
}

// TestShinglesFallBackToCharacters documents why the short path exists: a
// two-word message has no three-word shingle to take.
func TestShinglesFallBackToCharacters(t *testing.T) {
	if got := jaccard(shingles("lets goo"), shingles("letsgoo")); got != 1 {
		t.Errorf("jaccard of the two hype spellings = %v, want 1", got)
	}
	if got := jaccard(shingles("ily"), shingles("❤️ u")); got != 0 {
		t.Errorf("jaccard of two different short messages = %v, want 0", got)
	}
}
