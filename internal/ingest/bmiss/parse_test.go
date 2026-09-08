package bmiss

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gurpreetsingh/afterglow/internal/ingest"
)

const fixtureDir = "../../../testdata/bmiss/runs"

// expectation mirrors the *.expected.json sidecar each fixture carries. Only the
// fields the parser can speak to are read here; the rest describe store and
// prefilter behaviour and are asserted by those packages.
type expectation struct {
	Description   string   `json:"description"`
	Status        string   `json:"status"`
	ParsedRows    int      `json:"parsed_rows"`
	Inserted      int      `json:"inserted"`
	Rejected      int      `json:"rejected"`
	RejectReasons []string `json:"reject_reasons"`
	Aborts        bool     `json:"aborts"`
	Quotable      *int     `json:"quotable"`
}

func loadFixture(t *testing.T, name string) (Run, error, expectation) {
	t.Helper()

	f, err := os.Open(filepath.Join(fixtureDir, name+".jsonl"))
	if err != nil {
		t.Fatalf("opening fixture: %v", err)
	}
	defer f.Close()

	raw, err := os.ReadFile(filepath.Join(fixtureDir, name+".expected.json"))
	if err != nil {
		t.Fatalf("reading expectation: %v", err)
	}
	var exp expectation
	if err := json.Unmarshal(raw, &exp); err != nil {
		t.Fatalf("parsing expectation: %v", err)
	}

	run, parseErr := Parse(f)
	return run, parseErr, exp
}

// TestFixturesParseAsExpected walks every committed fixture and holds the parser
// to the sidecar that was written before the parser existed.
func TestFixturesParseAsExpected(t *testing.T) {
	entries, err := os.ReadDir(fixtureDir)
	if err != nil {
		t.Fatalf("reading fixture dir: %v", err)
	}

	var names []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".jsonl") {
			names = append(names, strings.TrimSuffix(e.Name(), ".jsonl"))
		}
	}
	if len(names) == 0 {
		t.Fatal("no fixtures found — the fixture set is the contract, it must not be empty")
	}

	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			run, err, exp := loadFixture(t, name)

			if exp.Aborts {
				if err == nil {
					t.Fatalf("%s: expected the file to be refused, but it parsed cleanly.\n%s",
						name, exp.Description)
				}
				return
			}
			if err != nil {
				t.Fatalf("%s: unexpected parse error: %v\n%s", name, err, exp.Description)
			}

			// ParsedRows is what the parser sees; Inserted is what survives
			// store-level dedupe. They differ wherever a fixture deliberately
			// repeats itself, which is most of the interesting ones.
			if got := len(run.Messages); got != exp.ParsedRows {
				t.Errorf("%s: parsed %d messages, expectation says %d rows", name, got, exp.ParsedRows)
			}
			if got := len(run.Rejects); got != exp.Rejected {
				t.Errorf("%s: %d rejects, expectation says %d (%v)",
					name, got, exp.Rejected, run.Rejects)
			}
			if exp.Quotable != nil {
				n := 0
				for _, m := range run.Messages {
					if m.Quotable() {
						n++
					}
				}
				if n != *exp.Quotable {
					t.Errorf("%s: %d quotable messages, expectation says %d", name, n, *exp.Quotable)
				}
			}
		})
	}
}

func TestBaselineRoundTripsTextByteForByte(t *testing.T) {
	run, err, _ := loadFixture(t, "session-12-unicode")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	// The fixture is the source of truth for what the viewer typed. Re-read the
	// raw JSON independently of the parser and compare.
	f, err := os.Open(filepath.Join(fixtureDir, "session-12-unicode.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	var wantTexts, wantHandles []string
	dec := json.NewDecoder(f)
	for {
		var rec map[string]any
		if err := dec.Decode(&rec); err != nil {
			break
		}
		if rec["type"] == "row" {
			wantTexts = append(wantTexts, rec["text"].(string))
			wantHandles = append(wantHandles, rec["handle"].(string))
		}
	}

	if len(run.Messages) != len(wantTexts) {
		t.Fatalf("parsed %d messages, fixture has %d rows", len(run.Messages), len(wantTexts))
	}
	for i, m := range run.Messages {
		if m.Text != wantTexts[i] {
			t.Errorf("row %d text altered:\n got: %q\nwant: %q", i, m.Text, wantTexts[i])
		}
		if m.AuthorHandle != wantHandles[i] {
			t.Errorf("row %d handle altered:\n got: %q\nwant: %q", i, m.AuthorHandle, wantHandles[i])
		}
	}
}

func TestUnicodeFixtureFoldsHandlesCorrectly(t *testing.T) {
	run, err, _ := loadFixture(t, "session-12-unicode")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	keys := map[string]string{} // raw handle -> author key
	for _, m := range run.Messages {
		keys[m.AuthorHandle] = m.AuthorKey
	}

	if keys["kai_wr​"] != "kai_wr" {
		t.Errorf("a trailing zero-width must fold away, got %q", keys["kai_wr​"])
	}
	if keys["ｋａｉ"] != "kai" {
		t.Errorf("a fullwidth handle must fold to ascii, got %q", keys["ｋａｉ"])
	}
	if keys["kаi"] == "kai" {
		t.Error("a Cyrillic homoglyph must NOT fold onto the Latin handle — that would let a " +
			"lookalike inherit a real regular's standing")
	}
}

func TestSystemNoiseIsStoredButNotQuotable(t *testing.T) {
	run, err, _ := loadFixture(t, "session-10-system-noise")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	var quotable, counts int
	for _, m := range run.Messages {
		if m.Quotable() {
			quotable++
			if m.AuthorHandle != "dee_" {
				t.Errorf("%q by %q must not be quotable", m.Text, m.AuthorHandle)
			}
		}
		if m.CountsForRelationship() {
			counts++
		}
	}

	if quotable != 1 {
		t.Errorf("%d quotable messages, want exactly 1 (dee_'s line)", quotable)
	}
	// Join, gift and like rows are the only attendance evidence Bmiss gives us
	// for viewers who never speak, so they must still count.
	if counts < 5 {
		t.Errorf("%d messages count for relationship signals, want at least 5 — join and gift "+
			"rows are attendance evidence and must not be discarded", counts)
	}
}

func TestGiftTextIsNeverQuotable(t *testing.T) {
	// "sent a Rocket" is a sentence the app wrote. Quoting it would attribute
	// words to a viewer who never typed them.
	run, err, _ := loadFixture(t, "session-10-system-noise")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	for _, m := range run.Messages {
		if m.Kind == ingest.KindGift && m.Quotable() {
			t.Errorf("gift row %q by %q is quotable; the app wrote that text, not the viewer",
				m.Text, m.AuthorHandle)
		}
	}
}

func TestCrashedRunIsAccepted(t *testing.T) {
	run, err, _ := loadFixture(t, "session-05-crash-no-end")
	if err != nil {
		t.Fatalf("a crashed capture must still parse: %v", err)
	}
	if !run.Crashed() {
		t.Error("run should report as crashed — it has no run_end record")
	}
	if len(run.Messages) == 0 {
		t.Error("everything written before the crash must be kept; crashed runs are exactly " +
			"the data we most need")
	}

	var tornTail int
	for _, r := range run.Rejects {
		if r.Reason == RejectTruncatedTail {
			tornTail++
		}
	}
	if tornTail != 1 {
		t.Errorf("%d truncated-tail rejects, want 1 — a half-written final line is the "+
			"signature of a crash and must be classified as truncation, not corruption", tornTail)
	}
}

func TestMalformedFileIsRefusedEntirely(t *testing.T) {
	run, err, _ := loadFixture(t, "session-06-malformed")
	if err == nil {
		t.Fatal("a file above the reject threshold must be refused")
	}
	if !strings.Contains(err.Error(), "reject rate above threshold") {
		t.Errorf("error should name the reject rate, got: %v", err)
	}

	// Every contract reject reason should be represented, so the fixture keeps
	// earning its place as the reject-policy specification.
	got := map[RejectReason]bool{}
	for _, r := range run.Rejects {
		got[r.Reason] = true
	}
	for _, want := range []RejectReason{
		RejectInvalidJSON, RejectUnknownType, RejectUnknownVersion,
		RejectMissingHandle, RejectKeyMismatch, RejectKeyMalformed,
		RejectBadTimestamp, RejectOversizeLine,
	} {
		if !got[want] {
			t.Errorf("fixture should exercise reject reason %q but the parser did not produce it", want)
		}
	}
}

func TestHeaderlessFileIsRefused(t *testing.T) {
	body := `{"v":1,"type":"row","run_id":"r-x","session_id":"s","handle":"kai","text":"hi"}` + "\n"
	if _, err := Parse(strings.NewReader(body)); err == nil {
		t.Fatal("a file without a run_start header must be refused — we would not know which " +
			"stream or channel it belongs to")
	}
}

func TestKeyMismatchIsRejectedNotRepaired(t *testing.T) {
	run, _, _ := loadFixture(t, "session-06-malformed")
	for _, m := range run.Messages {
		if m.Text == "key says otherwise" {
			t.Error("a row whose msg_key disagrees with the derivation must be rejected, " +
				"never silently corrected — a mismatch means producer and reader disagree " +
				"and dedupe would break invisibly")
		}
	}
}

func TestAllFixtureKeysVerify(t *testing.T) {
	// Closes the cross-language loop: fixtures are generated in Python, and
	// every key in them must verify against the Go derivation.
	entries, _ := os.ReadDir(fixtureDir)
	checked := 0
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".jsonl") || strings.Contains(name, "malformed") {
			continue
		}
		f, err := os.Open(filepath.Join(fixtureDir, name))
		if err != nil {
			t.Fatal(err)
		}
		dec := json.NewDecoder(f)
		for {
			var rec Row
			if err := dec.Decode(&rec); err != nil {
				break
			}
			if rec.Type != TypeRow {
				continue
			}
			kind := KindFromRow(rec.RowKind)
			if !ingest.VerifyMessageKey(rec.MsgKey, rec.SessionID, rec.Handle, rec.Text, kind) {
				t.Errorf("%s: msg_key %s does not verify for handle=%q text=%q kind=%q",
					name, rec.MsgKey, rec.Handle, rec.Text, rec.RowKind)
			}
			checked++
		}
		f.Close()
	}
	if checked == 0 {
		t.Fatal("no keys were checked")
	}
	t.Logf("verified %d fixture keys against the Go derivation", checked)
}
