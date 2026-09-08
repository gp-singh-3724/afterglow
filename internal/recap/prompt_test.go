package recap

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// goldenRequestPath is the byte-for-byte record of the request we send.
const goldenRequestPath = llmDir + "/golden_request.json"

// TestGoldenRequest is the tripwire under the prompt.
//
// It catches three different things at once, which is why it is worth the
// maintenance: an accidental edit to the rules the model is given, any
// non-determinism in assembly (map iteration, unsorted authors, a timestamp
// creeping in), and anyone adding a field to the schema that could carry prose.
// A diff here is never "just update the golden file" — it is a prompt change,
// and a prompt change is a product change.
//
// Re-record with: go test ./internal/recap -run TestGoldenRequest -update
func TestGoldenRequest(t *testing.T) {
	fx := loadLLMFixture(t)

	got, err := json.MarshalIndent(fx.Request, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')

	if *updateGolden {
		if err := os.WriteFile(goldenRequestPath, got, 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("rewrote %s", goldenRequestPath)
		return
	}

	want, err := os.ReadFile(goldenRequestPath)
	if err != nil {
		t.Fatalf("reading the golden request: %v (re-record with -update-golden)", err)
	}
	if string(got) != string(want) {
		t.Errorf("the assembled request no longer matches %s.\n"+
			"This is a prompt change, not a stale file. Read the diff before re-recording.\n"+
			"got %d bytes, want %d bytes\n%s", goldenRequestPath, len(got), len(want),
			firstDifference(string(want), string(got)))
	}
}

// TestRequestIsDeterministic proves assembly does not depend on map order.
//
// Go randomises map iteration per run, so a single build could pass by luck.
// Building the same input repeatedly inside one process is the cheap way to
// catch it; a recap that reshuffles between two runs over one log would make
// the page untrustworthy in exactly the way attribution is meant to prevent.
func TestRequestIsDeterministic(t *testing.T) {
	fx := loadLLMFixture(t)
	first := fx.Request

	for i := 0; i < 20; i++ {
		again := loadLLMFixture(t).Request
		if again.User != first.User {
			t.Fatalf("run %d assembled a different user turn", i)
		}
		if again.CandidateSetSHA != first.CandidateSetSHA {
			t.Fatalf("run %d hashed the candidate set differently", i)
		}
	}
}

// TestStandingIsSentAsABucketNeverAFloat pins the choice that keeps the two
// halves of the ranking apart.
//
// Sending "0.7341" would invite the model to re-sort by our number instead of
// reading the messages, which defeats the whole division of labour: the server
// ranks, the model judges. The AUTHORS section must therefore carry no float at
// all.
func TestStandingIsSentAsABucketNeverAFloat(t *testing.T) {
	fx := loadLLMFixture(t)
	authors := sectionOf(t, fx.Request.User, "AUTHORS")

	buckets := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(authors), "\n") {
		var fact map[string]any
		if err := json.Unmarshal([]byte(line), &fact); err != nil {
			t.Fatalf("author line %q: %v", line, err)
		}
		standing, _ := fact["standing"].(string)
		switch StandingBucket(standing) {
		case StandingNew, StandingOccasional, StandingRegular, StandingCore:
			buckets[standing] = true
		default:
			t.Errorf("author line %q carries standing %q, which is not a bucket", line, standing)
		}
		for key, value := range fact {
			if f, ok := value.(float64); ok && f != float64(int(f)) {
				t.Errorf("author line %q carries a fractional %s = %v; standing must never be a raw score", line, key, f)
			}
		}
	}
	if len(buckets) < 3 {
		t.Errorf("the fixture only produced %d distinct standing buckets; it is not exercising the mapping", len(buckets))
	}
}

// TestAuthorFactsAreHoistedNotRepeated pins the saving that pays for itself.
//
// Standing does not change within a session, so repeating it on every one of a
// regular's messages costs roughly a fifth of the candidate budget for nothing.
// The check is structural rather than a byte count: no candidate line may carry
// a standing field at all.
func TestAuthorFactsAreHoistedNotRepeated(t *testing.T) {
	fx := loadLLMFixture(t)

	authorLines := strings.Count(strings.TrimSpace(sectionOf(t, fx.Request.User, "AUTHORS")), "\n") + 1
	if authorLines >= len(fx.Request.Order) {
		t.Fatalf("%d author lines for %d candidates: nothing was hoisted", authorLines, len(fx.Request.Order))
	}

	for _, line := range strings.Split(strings.TrimSpace(sectionOf(t, fx.Request.User, "CANDIDATES")), "\n") {
		var c map[string]any
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			t.Fatalf("candidate line %q: %v", line, err)
		}
		for _, banned := range []string{"standing", "streams_seen", "first_time", "returning"} {
			if _, present := c[banned]; present {
				t.Errorf("candidate line carries %q; author facts belong in the AUTHORS section", banned)
			}
		}
	}
}

// TestRealHandlesAreSent pins the decision not to alias.
//
// Handles appear INSIDE message text — "kai is right", "@anaya same" — so
// aliasing the author column while leaving the text alone would break every
// in-joke and reply the model has to read to judge a message. Opted-out handles
// never reach here at all: prefilter S1 removed them before anything was built.
func TestRealHandlesAreSent(t *testing.T) {
	fx := loadLLMFixture(t)
	for _, id := range fx.Request.Order {
		c := fx.Request.Sent[id]
		if !strings.Contains(fx.Request.User, `"who":`+quote(c.Handle)) {
			t.Fatalf("handle %q was not sent verbatim", c.Handle)
		}
	}
}

// TestCandidateTextIsByteForByte is the rule the whole product rests on, tested
// at the last point before the bytes leave the process.
func TestCandidateTextIsByteForByte(t *testing.T) {
	fx := loadLLMFixture(t)
	for _, m := range fx.Messages {
		if !m.Quotable() {
			continue
		}
		// Being dropped by the prefilter is fine. Being CHANGED is not.
		for _, id := range fx.Request.Order {
			if fx.Request.Sent[id].MessageID == m.ID && fx.Request.Sent[id].Text != m.Text {
				t.Fatalf("message %d was altered on the way to the model", m.ID)
			}
		}
	}
}

// TestCandidatesAreSortedByTimeThenID pins the order the golden test depends on
// and the order the model needs to read a conversation at all.
func TestCandidatesAreSortedByTimeThenID(t *testing.T) {
	fx := loadLLMFixture(t)
	var prev Candidate
	for i, id := range fx.Request.Order {
		c := fx.Request.Sent[id]
		if i > 0 {
			if c.SentAt.Before(prev.SentAt) ||
				(c.SentAt.Equal(prev.SentAt) && c.MessageID < prev.MessageID) {
				t.Fatalf("candidate %s is out of order", id)
			}
		}
		prev = c
	}
}

// TestRequestRefusesMoreCandidatesThanIDsCanName proves the id space is a hard
// boundary rather than a hope. Sending a line the model can read and cannot
// cite is worse than not sending it.
func TestRequestRefusesMoreCandidatesThanIDsCanName(t *testing.T) {
	base := time.Date(2026, 9, 6, 19, 0, 0, 0, time.UTC)
	cs := make([]Candidate, MaxCandidateID+1)
	for i := range cs {
		cs[i] = Candidate{MessageID: int64(i + 1), Handle: "x", Text: "hi", SentAt: base.Add(time.Duration(i) * time.Second)}
	}
	if _, err := BuildRequest(PromptInput{Model: "m", Candidates: cs}); err == nil {
		t.Fatal("built a request naming more candidates than the id space holds")
	}
}

// TestSystemBlocksAreStableThenVariable pins the ordering the cache breakpoints
// exist to force.
//
// The caching itself saves almost nothing here — fifty recaps a day against a
// five-minute TTL is a miss almost every time. The ordering is the real value:
// global rules first, per-channel calibration second, the session last.
func TestSystemBlocksAreStableThenVariable(t *testing.T) {
	fx := loadLLMFixture(t)
	if len(fx.Request.System) != 2 {
		t.Fatalf("got %d system blocks, want 2", len(fx.Request.System))
	}
	if fx.Request.System[0].Text != globalRules {
		t.Error("block A is not the global rules")
	}
	for i, b := range fx.Request.System {
		if !b.CacheBreakpoint {
			t.Errorf("block %d has no cache breakpoint", i)
		}
	}
	if strings.Contains(fx.Request.System[0].Text, "anaya") {
		t.Error("the global rules mention a channel; per-channel copy belongs in block B")
	}
	if !strings.Contains(fx.Request.System[1].Text, "anaya") {
		t.Error("the calibration block does not name the channel it calibrates")
	}
}

// TestCandidateSetSHAChangesWithTheCandidates proves the fixture key is
// actually load-bearing: it must move when the set moves, or a recorded
// response would keep matching a set it was never recorded against.
func TestCandidateSetSHAChangesWithTheCandidates(t *testing.T) {
	fx := loadLLMFixture(t)

	shorter := fx.Result.Kept[:len(fx.Result.Kept)-1]
	other, err := BuildRequest(PromptInput{Model: SelectionModel, Candidates: shorter})
	if err != nil {
		t.Fatal(err)
	}
	if other.CandidateSetSHA == fx.Request.CandidateSetSHA {
		t.Fatal("dropping a candidate did not change the candidate-set hash")
	}
	if hex.EncodeToString(fx.Request.CandidateSetSHA[:]) == "" {
		t.Fatal("empty hash")
	}
}

// --- helpers --------------------------------------------------------------

func sectionOf(t *testing.T, user, name string) string {
	t.Helper()
	start := strings.Index(user, name+"\n")
	if start < 0 {
		t.Fatalf("the user turn has no %s section", name)
	}
	body := user[start+len(name)+1:]
	if end := strings.Index(body, "\n\n"); end >= 0 {
		return body[:end]
	}
	return body
}

func quote(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func firstDifference(want, got string) string {
	w, g := strings.Split(want, "\n"), strings.Split(got, "\n")
	for i := 0; i < len(w) || i < len(g); i++ {
		var wl, gl string
		if i < len(w) {
			wl = w[i]
		}
		if i < len(g) {
			gl = g[i]
		}
		if wl != gl {
			return "first difference at line " + strconv.Itoa(i+1) + ":\n  want: " + wl + "\n  got:  " + gl
		}
	}
	return ""
}
