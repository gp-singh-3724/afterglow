package recap

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gurpreetsingh/afterglow/internal/ingest"
	"github.com/gurpreetsingh/afterglow/internal/ingest/bmiss"
	"github.com/gurpreetsingh/afterglow/internal/store"
)

const (
	llmDir     = "../../testdata/llm"
	hostileDir = "../../testdata/hostile"
)

// llmFixture is the one full-length session this half of the package is tested
// against: a real capture file, parsed by the real parser, deduped the way the
// store dedupes, scored against a real attendance history.
//
// Everything in testdata/bmiss/runs/ is a single-decision fixture far below the
// prefilter's floors, which is exactly right for testing one decision and
// useless for driving a recap end to end. This is the other one.
type llmFixture struct {
	Messages []store.Message
	History  []store.AuthorSession
	Target   TargetSession
	Captured int
	Signals  map[string]Signals
	Request  Request
	Result   Result
	Tier     CorpusTier
}

type historyDoc struct {
	TargetOrdinal    int              `json:"target_ordinal"`
	TargetDate       string           `json:"target_date"`
	FirstSessionDate string           `json:"first_session_date"`
	Attendance       map[string][]int `json:"attendance"`
}

// loadLLMFixture builds everything downstream of the store for the fixture
// session. No network, no database, no clock.
func loadLLMFixture(t *testing.T) *llmFixture {
	t.Helper()

	f, err := os.Open(filepath.Join(llmDir, "session-recap.jsonl"))
	if err != nil {
		t.Fatalf("opening the recap session fixture: %v", err)
	}
	defer f.Close()

	run, err := bmiss.Parse(f)
	if err != nil {
		t.Fatalf("parsing the recap session fixture: %v", err)
	}
	if len(run.Rejects) != 0 {
		t.Fatalf("the recap session fixture has %d rejects and must be clean: %v", len(run.Rejects), run.Rejects)
	}

	var doc historyDoc
	readJSONFixture(t, filepath.Join(llmDir, "history.json"), &doc)
	firstDate, err := time.Parse("2006-01-02", doc.FirstSessionDate)
	if err != nil {
		t.Fatalf("history.json first_session_date: %v", err)
	}
	targetDate, err := time.Parse("2006-01-02", doc.TargetDate)
	if err != nil {
		t.Fatalf("history.json target_date: %v", err)
	}

	fx := &llmFixture{
		Target:   TargetSession{Ordinal: doc.TargetOrdinal, Date: targetDate},
		Captured: doc.TargetOrdinal,
	}
	fx.Tier = TierFor(fx.Target.PriorSessions())

	// Message ids stand in for the ones Postgres would assign, allocated in
	// capture order so they are stable across runs.
	seen := map[[16]byte]bool{}
	for _, m := range run.Messages {
		key := ingest.DedupeKey(m, run.Header.SessionID)
		if seen[key] {
			continue
		}
		seen[key] = true
		fx.Messages = append(fx.Messages, store.Message{
			Message:   m,
			ID:        int64(len(fx.Messages) + 1),
			SessionID: 1,
		})
	}

	// Weekly streams, so every tenure and gap figure reads in whole weeks.
	for handle, ordinals := range doc.Attendance {
		for _, n := range ordinals {
			fx.History = append(fx.History, store.AuthorSession{
				AuthorKey:      ingest.AuthorKey(handle),
				DisplayHandle:  handle,
				SessionID:      int64(n),
				SessionOrdinal: n,
				SessionDate:    firstDate.AddDate(0, 0, 7*(n-1)),
				MessageCount:   3,
			})
		}
	}

	tonight := map[string]int{}
	handles := map[string]string{}
	for _, m := range fx.Messages {
		tonight[m.AuthorKey]++
		handles[m.AuthorKey] = m.AuthorHandle
	}
	fx.Signals = deriveAllSignals(fx.History, tonight, fx.Target)

	scores := map[string]float64{}
	firstTimers := map[string]bool{}
	sigs := make([]Signals, 0, len(fx.Signals))
	for _, s := range fx.Signals {
		sigs = append(sigs, s)
	}
	for _, a := range RankAuthors(sigs, fx.Target.PriorSessions(), DefaultWeights()) {
		scores[a.Handle] = a.Score
		if a.Signals.FirstTimeSpeaker {
			firstTimers[a.Handle] = true
		}
	}

	var cs []Candidate
	for _, m := range fx.Messages {
		c, ok := NewCandidate(m.ID, m.Message)
		if !ok {
			continue
		}
		c.AuthorScore = scores[m.AuthorKey]
		cs = append(cs, c)
	}

	fx.Result, err = Prefilter(cs, SessionFacts{
		StreamerKey:       ingest.AuthorKey(run.Header.TargetHandle),
		FirstTimeSpeakers: firstTimers,
		Tier:              fx.Tier,
	}, DefaultConfig())
	if err != nil {
		t.Fatalf("prefiltering the recap session fixture: %v", err)
	}

	fx.Request, err = BuildRequest(PromptInput{
		Model:     SelectionModel,
		MaxTokens: SelectionMaxTokens,
		Channel: ChannelFacts{
			Handle:          run.Header.TargetHandle,
			DisplayName:     run.Header.TargetHandle,
			Tier:            fx.Tier,
			StreamsCaptured: fx.Captured,
		},
		Session: SessionBrief{
			Buckets:         DefaultConfig().Buckets,
			DurationMinutes: spanMinutes(fx.Result.Kept),
			TimingExact:     allTimingExact(fx.Messages),
			DistinctHandles: fx.Result.DistinctHandles,
		},
		Authors:    authorFacts(fx.Result.Kept, fx.Signals, handles),
		Candidates: fx.Result.Kept,
	})
	if err != nil {
		t.Fatalf("building the request: %v", err)
	}
	return fx
}

// idOf finds the candidate id a message text was sent under. Tests name
// messages by what they say, because that is what a human reviewing this file
// can check.
func (fx *llmFixture) idOf(t *testing.T, handle, text string) string {
	t.Helper()
	for _, id := range fx.Request.Order {
		c := fx.Request.Sent[id]
		if c.Handle == handle && c.Text == text {
			return id
		}
	}
	t.Fatalf("no candidate from %q saying %q was sent", handle, text)
	return ""
}
