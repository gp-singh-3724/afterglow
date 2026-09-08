package recap

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/gurpreetsingh/afterglow/internal/ingest"
	"github.com/gurpreetsingh/afterglow/internal/ingest/bmiss"
)

// historyDir is the 50-stream attendance corpus. Everything in this package is
// tested against it or against hand-built Signals; nothing here opens a socket.
const historyDir = "../../testdata/bmiss/history"

// corpusStream is one captured stream, deduplicated the way the store would
// deduplicate it.
type corpusStream struct {
	Ordinal  int
	Date     time.Time
	Messages []ingest.Message
}

// testCorpus is the whole history, indexed the way the scorer wants it.
//
// Two per-session counts are kept, and the difference between them matters.
// attend counts everything that CountsForRelationship — joins, gifts and
// emote-only rows included — because turning up is turning up. quotable counts
// only rows that pass Message.Quotable(). Standing is computed from the first;
// who is even eligible to appear on the page is decided by the second. That is
// how dev_null can be present at all fifty streams and still never reach the
// ranking.
type testCorpus struct {
	streams  []corpusStream
	attend   map[string][]Attendance // author key -> every session they were present in
	quotable map[int]map[string]int  // session ordinal -> author key -> quotable messages
	optedOut map[string]bool
}

// loadHistoryCorpus reads testdata/bmiss/history through the real parser.
//
// It goes through bmiss.Parse rather than reading the JSON directly so that the
// attendance the scorer is tested against is the attendance the pipeline would
// actually see, including the dedupe. Session ordinal is file order, which is
// stream date order, which is what store.SessionOrdinal reports.
func loadHistoryCorpus(t *testing.T) *testCorpus {
	t.Helper()

	paths, err := filepath.Glob(filepath.Join(historyDir, "stream-*.jsonl"))
	if err != nil {
		t.Fatalf("globbing history corpus: %v", err)
	}
	if len(paths) != 50 {
		t.Fatalf("history corpus has %d streams, want 50", len(paths))
	}
	sort.Strings(paths)

	c := &testCorpus{
		attend:   map[string][]Attendance{},
		quotable: map[int]map[string]int{},
		optedOut: map[string]bool{},
	}

	for i, path := range paths {
		f, err := os.Open(path)
		if err != nil {
			t.Fatalf("opening %s: %v", path, err)
		}
		run, err := bmiss.Parse(f)
		f.Close()
		if err != nil {
			t.Fatalf("parsing %s: %v", path, err)
		}
		if len(run.Rejects) != 0 {
			t.Fatalf("%s: %d rejects, the corpus must be clean: %v", path, len(run.Rejects), run.Rejects)
		}

		ordinal := i + 1
		stream := corpusStream{Ordinal: ordinal, Date: run.Header.At}

		// Dedupe exactly as store.InsertMessages does: one row per
		// (session, dedupe key). dev_null's six emote-only rows collapse to
		// one, which is the contract's intended under-count of spammers.
		seen := map[[16]byte]bool{}
		counts := map[string]int{}
		c.quotable[ordinal] = map[string]int{}
		for _, m := range run.Messages {
			key := ingest.DedupeKey(m, run.Header.SessionID)
			if seen[key] {
				continue
			}
			seen[key] = true
			stream.Messages = append(stream.Messages, m)
			if m.CountsForRelationship() {
				counts[m.AuthorKey]++
			}
			if m.Quotable() {
				c.quotable[ordinal][m.AuthorKey]++
			}
		}

		for author, n := range counts {
			c.attend[author] = append(c.attend[author], Attendance{
				SessionOrdinal: ordinal,
				Date:           stream.Date,
				MessageCount:   n,
			})
		}
		c.streams = append(c.streams, stream)
	}

	for author := range c.attend {
		sort.Slice(c.attend[author], func(i, j int) bool {
			return c.attend[author][i].SessionOrdinal < c.attend[author][j].SessionOrdinal
		})
	}

	for _, h := range readOptOuts(t) {
		c.optedOut[ingest.AuthorKey(h)] = true
	}
	return c
}

// history returns a handle's FULL attendance, including sessions at or after any
// target. Handing the scorer the future on purpose is how the no-future-leak
// test proves DeriveSignals trims it rather than trusting the caller.
func (c *testCorpus) history(handle string) HandleHistory {
	return HandleHistory{Handle: handle, Sessions: c.attend[handle]}
}

func (c *testCorpus) target(ordinal int) TargetSession {
	return TargetSession{Ordinal: ordinal, Date: c.streams[ordinal-1].Date}
}

// messagesIn reports how many distinct messages a handle contributed to one
// session, 0 when they were not there. This is the presence count, so it is
// what DeriveSignals is given: attendance is attendance whether or not any of
// it was quotable.
func (c *testCorpus) messagesIn(handle string, ordinal int) int {
	for _, a := range c.attend[handle] {
		if a.SessionOrdinal == ordinal {
			return a.MessageCount
		}
	}
	return 0
}

// handlesIn lists, sorted, every handle present in one session.
func (c *testCorpus) handlesIn(ordinal int) []string {
	var out []string
	for handle, sessions := range c.attend {
		for _, a := range sessions {
			if a.SessionOrdinal == ordinal {
				out = append(out, handle)
				break
			}
		}
	}
	sort.Strings(out)
	return out
}

// speakersIn lists, sorted, every handle with at least one quotable message in
// one session. This is the candidate set the recap pipeline ranks: someone with
// nothing quotable has nothing to put on the page, however long they have been
// showing up.
func (c *testCorpus) speakersIn(ordinal int) []string {
	var out []string
	for handle := range c.quotable[ordinal] {
		out = append(out, handle)
	}
	sort.Strings(out)
	return out
}

// signalsFor derives signals for every handle the pipeline could quote tonight,
// minus the opted-out ones. This is the shape the recap pipeline hands to
// RankAuthors.
func (c *testCorpus) signalsFor(ordinal int, includeOptedOut bool) []Signals {
	t := c.target(ordinal)
	var out []Signals
	for _, handle := range c.speakersIn(ordinal) {
		if !includeOptedOut && c.optedOut[handle] {
			continue
		}
		out = append(out, DeriveSignals(c.history(handle), t, c.messagesIn(handle, ordinal)))
	}
	return out
}

// readJSONFixture decodes a committed fixture. A missing or malformed fixture
// fails the test rather than being tolerated: these files are the only thing
// standing between the scorer and an unverified claim on the page.
func readJSONFixture(t *testing.T, path string, into any) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}
	if err := json.Unmarshal(raw, into); err != nil {
		t.Fatalf("parsing %s: %v", path, err)
	}
}

func readOptOuts(t *testing.T) []string {
	t.Helper()
	var doc struct {
		AuthorKeys []string `json:"author_keys"`
	}
	readJSONFixture(t, filepath.Join(historyDir, "optouts.json"), &doc)
	if len(doc.AuthorKeys) == 0 {
		t.Fatal("optouts.json lists nobody; the opt-out tests would pass vacuously")
	}
	return doc.AuthorKeys
}

// TestCorpusShape pins the personas themselves. If a generator change quietly
// moves someone, every expectation downstream would still "pass" against the
// new shape, so the shape is asserted first and separately.
func TestCorpusShape(t *testing.T) {
	c := loadHistoryCorpus(t)

	want := map[string]int{
		"kai":      47, // the PROJECT.md streaks example
		"mira":     15, // 1..12 then back at 45, 46, 47
		"steady":   20, // the evenly spaced control
		"dev_null": 50, // present always, quotable never
		"ghost":    30, // present a lot, opted out
		"newvoice": 1,  // stream 50 only
	}
	for handle, n := range want {
		if got := len(c.attend[handle]); got != n {
			t.Errorf("%s attended %d sessions, want %d", handle, got, n)
		}
	}

	oncers := 0
	for handle, sessions := range c.attend {
		if strings.HasPrefix(handle, "oncer_") {
			oncers++
			if len(sessions) != 1 {
				t.Errorf("%s attended %d sessions, a oncer attends exactly 1", handle, len(sessions))
			}
		}
	}
	if oncers != 300 {
		t.Errorf("corpus has %d oncers, want 300 — the long tail must be big enough to swamp the stats if it were going to", oncers)
	}
}

// TestSpammerHasNothingQuotable is the other half of "dev_null must not rank".
//
// Scoring cannot tell an emote from a sentence; Quotable() can, and it is the
// gate every quote path goes through. dev_null is present in all fifty streams,
// so its presence signals are genuinely strong — and it still contributes
// nothing to the page, because none of its rows are words a viewer typed.
func TestSpammerHasNothingQuotable(t *testing.T) {
	c := loadHistoryCorpus(t)

	quotable, present := 0, 0
	for _, s := range c.streams {
		for _, m := range s.Messages {
			if m.AuthorKey != "dev_null" {
				continue
			}
			present++
			if m.Quotable() {
				quotable++
			}
		}
	}
	if present == 0 {
		t.Fatal("dev_null has no rows at all; the fixture is not testing anything")
	}
	if quotable != 0 {
		t.Errorf("dev_null has %d quotable messages, want 0", quotable)
	}
}

// TestSpammerNeverReachesTheRanking closes the loop on dev_null.
//
// Its relationship signals are genuinely the strongest in the corpus — fifty of
// fifty streams, never missed one — and if the ranking were fed every handle
// that turned up, it would sit at the top of the page. It never gets there,
// because the set handed to RankAuthors is the set of people with something
// quotable, and dev_null has never said a word.
func TestSpammerNeverReachesTheRanking(t *testing.T) {
	c := loadHistoryCorpus(t)

	sig := DeriveSignals(c.history("dev_null"), c.target(50), c.messagesIn("dev_null", 50))
	if sig.SessionsSeen != 50 {
		t.Fatalf("dev_null SessionsSeen = %d, want 50 — presence is presence", sig.SessionsSeen)
	}

	for _, a := range RankAuthors(c.signalsFor(50, false), c.target(50).PriorSessions(), DefaultWeights()) {
		if a.Handle == "dev_null" {
			t.Fatal("dev_null reached the ranking")
		}
	}
}
