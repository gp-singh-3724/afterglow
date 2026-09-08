package recap

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

// TestWireLineIsWhatTheRequestSends. The budget is measured over these bytes,
// so a second serialisation anywhere would make the number the trim decides on
// stop describing the request that is actually sent.
func TestWireLineIsTheExactBytes(t *testing.T) {
	c := Candidate{
		MessageID: 4212,
		Handle:    "kai_wr",
		Text:      "i've been here every sunday since march, don't stop",
		Offset:    93 * time.Minute,
		Bucket:    7,
		EchoCount: 1,
	}
	line, err := WireLine("c12", c)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"id":"c12","t":5580,"b":7,"who":"kai_wr","text":"i've been here every sunday since march, don't stop"}`
	if string(line) != want {
		t.Errorf("WireLine =\n%s\nwant\n%s", line, want)
	}

	// And BuildRequest emits exactly this, byte for byte, for the same
	// candidate. One serialiser, called from both sides.
	c.SentAt = time.Date(2026, 9, 8, 20, 0, 0, 0, time.UTC)
	req, err := BuildRequest(PromptInput{
		Model: "m", MaxTokens: 1, Candidates: []Candidate{c},
		Session: SessionBrief{Buckets: 12},
	})
	if err != nil {
		t.Fatal(err)
	}
	first, _ := WireLine("c1", c)
	if !strings.Contains(req.User, string(first)+"\n") {
		t.Errorf("the assembled request does not carry the costed line:\n%s", req.User)
	}
}

// TestRequestOverheadCoversTheRealRequest.
//
// The trim seeds its budget with a constant for everything that is not a
// candidate or an author line. If the real rules, calibration block and tool
// schema outgrow it, a saturated set fits its own budget and is then refused by
// HardRequestCeiling -- which is a busy stream that never gets a recap.
func TestRequestOverheadCoversTheRealRequest(t *testing.T) {
	c := Candidate{
		MessageID: 1, Handle: "kai_wr", AuthorKey: "kai_wr", Text: "thank you",
		SentAt: time.Date(2026, 9, 8, 20, 0, 0, 0, time.UTC), EchoCount: 1,
	}
	req, err := BuildRequest(PromptInput{
		Model: SelectionModel, MaxTokens: SelectionMaxTokens,
		Channel:    ChannelFacts{Handle: "anaya", Tier: TierMature, StreamsCaptured: 40},
		Session:    SessionBrief{Buckets: 12, DurationMinutes: 210, DistinctHandles: 1},
		Authors:    []AuthorFact{{Handle: "kai_wr", Standing: StandingCore, SessionsSeen: 38}},
		Candidates: []Candidate{c},
	})
	if err != nil {
		t.Fatal(err)
	}
	line, _ := WireLine("c1", c)
	authorLine, _ := jsonLines([]AuthorFact{{Handle: "kai_wr", Standing: StandingCore, SessionsSeen: 38}})

	system := 0
	for _, b := range req.System {
		system += len(b.Text)
	}
	schema, _ := json.Marshal(req.Tool)
	assembled := len(req.User) + system + len(schema)
	overhead := assembled - (len(line) + 1) - len(authorLine)

	if overhead > requestOverheadBytes() {
		t.Errorf("the real request carries %d bytes of overhead, the trim reserves %d",
			overhead, requestOverheadBytes())
	}
	if len(authorLine) > DefaultConfig().AuthorFactReserveBytes {
		t.Errorf("an AUTHORS line is %d bytes, the reserve is %d",
			len(authorLine), DefaultConfig().AuthorFactReserveBytes)
	}
}

// TestEstimateTokensOverCounts. The estimate exists to keep us under a budget,
// so it must never come in below a realistic count.
func TestEstimateTokensOverCounts(t *testing.T) {
	body := []byte(strings.Repeat("that was genuinely the best run i've seen you do\n", 100))
	realistic := len(body) / 4 // English prose runs about four bytes per token
	got := EstimateTokens(body)
	if got <= realistic {
		t.Errorf("estimated %d tokens for %d bytes, which is not above the %d a real tokenizer would give",
			got, len(body), realistic)
	}
	if EstimateTokens(nil) != 0 {
		t.Error("an empty request does not cost tokens")
	}
}

// TestEstimateCandidateTokensChargesAuthorsAndOverhead.
//
// Standing was hoisted out of the candidate lines into a per-handle AUTHORS
// block, so it is a per-author cost. Two handles saying one thing each must
// cost more than one handle saying two, and both must sit above the fixed
// prompt overhead.
func TestEstimateCandidateTokensChargesAuthorsAndOverhead(t *testing.T) {
	cfg := DefaultConfig()
	oneHandle := []Candidate{
		{MessageID: 1, Handle: "kai_wr", AuthorKey: "kai_wr", Text: "ily", EchoCount: 1},
		{MessageID: 2, Handle: "kai_wr", AuthorKey: "kai_wr", Text: "ily", EchoCount: 1},
	}
	twoHandles := []Candidate{
		{MessageID: 1, Handle: "kai_wr", AuthorKey: "kai_wr", Text: "ily", EchoCount: 1},
		{MessageID: 2, Handle: "mira", AuthorKey: "mira", Text: "ily", EchoCount: 1},
	}

	floor := EstimateCandidateTokens(nil, cfg)
	if floor < EstimateTokens(make([]byte, requestOverheadBytes())) {
		t.Errorf("an empty candidate set estimates at %d tokens and does not cover the prompt overhead", floor)
	}
	if EstimateCandidateTokens(twoHandles, cfg) <= EstimateCandidateTokens(oneHandle, cfg) {
		t.Error("two handles cost no more than one; the AUTHORS block is not being charged per author")
	}
}

// TestConfigDefaultsAndOverrides pins per-channel calibration: absent keys keep
// the default, present keys win, and nothing in a channel's config can loosen a
// product-wide floor.
func TestConfigDefaultsAndOverrides(t *testing.T) {
	cfg, err := ConfigFromJSON(nil)
	if err != nil {
		t.Fatalf("empty config: %v", err)
	}
	if !reflect.DeepEqual(cfg, DefaultConfig()) {
		t.Errorf("an absent config is not the default config:\n%+v\n%+v", cfg, DefaultConfig())
	}

	cfg, err = ConfigFromJSON([]byte(`{"per_handle_cap": 3, "extra_deny_terms": ["clanker"]}`))
	if err != nil {
		t.Fatalf("valid config: %v", err)
	}
	if cfg.PerHandleCap != 3 {
		t.Errorf("per_handle_cap = %d, want the override 3", cfg.PerHandleCap)
	}
	if len(cfg.ExtraDenyTerms) != 1 {
		t.Errorf("extra_deny_terms = %v", cfg.ExtraDenyTerms)
	}
	if cfg.Buckets != DefaultConfig().Buckets || cfg.TokenBudget != CandidateTokenBudget {
		t.Error("an override wiped a key it did not mention")
	}

	for _, bad := range []string{
		`{"token_budget": 90000}`,
		`{"min_candidates": 10}`,
		`{"min_distinct_handles": 1}`,
		`{"buckets": 0}`,
		`{"per_handle_cap": 0}`,
		`{"near_dupe_threshold": 0}`,
		`{"near_dupe_threshold": 1.5}`,
		`{"max_text_bytes": -1}`,
		`{"buckets": "twelve"}`,
		`{"author_score_floor": -0.5}`,
		`{"salience_exempt_top_k": -1}`,
		`{"author_fact_reserve_bytes": -1}`,
		`{"near_dupe_block_compare_cap": 0}`,
	} {
		if _, err := ConfigFromJSON([]byte(bad)); err == nil {
			t.Errorf("config %s was accepted", bad)
		}
	}

	// A bad config stops the pipeline before it starts rather than running on
	// settings nobody chose.
	if _, err := Prefilter(nil, SessionFacts{}, Config{}); err == nil {
		t.Error("Prefilter accepted a zero config")
	}
}

// TestTooThinDeclines: below either floor there is no recap and no model call.
// Declining is correct behaviour, not a failure.
func TestTooThinDeclines(t *testing.T) {
	cfg := DefaultConfig()
	// Lifted so the count floor does not mask the distinct-handle floor.
	cfg.PerHandleCap = 50

	build := func(handles, each int) []Candidate {
		var cs []Candidate
		base := time.Date(2026, 9, 8, 20, 0, 0, 0, time.UTC)
		for h := 0; h < handles; h++ {
			for i := 0; i < each; i++ {
				handle := fmt.Sprintf("viewer_%d", h)
				cs = append(cs, Candidate{
					MessageID: int64(len(cs) + 1),
					Handle:    handle,
					AuthorKey: handle,
					Text:      fmt.Sprintf("thank you for tonight, message %d from %s", i, handle),
					SentAt:    base.Add(time.Duration(len(cs)) * time.Second),
					EchoCount: 1,
				})
			}
		}
		return cs
	}

	if _, err := Prefilter(build(2, 50), SessionFacts{StreamerKey: "anaya"}, cfg); !errors.Is(err, ErrTooThin) {
		t.Errorf("100 messages from 2 handles returned %v, want ErrTooThin", err)
	}
	if _, err := Prefilter(build(10, 5), SessionFacts{StreamerKey: "anaya"}, cfg); !errors.Is(err, ErrTooThin) {
		t.Errorf("50 messages returned %v, want ErrTooThin", err)
	}
	res, err := Prefilter(build(3, 50), SessionFacts{StreamerKey: "anaya"}, cfg)
	if err != nil {
		t.Fatalf("150 messages from 3 handles returned %v, want a recap", err)
	}
	if len(res.Kept) < MinCandidates || res.DistinctHandles < MinDistinctHandles {
		t.Errorf("kept %d candidates from %d handles", len(res.Kept), res.DistinctHandles)
	}
}

// TestTemporalStratification is why S8 is not a global top-N. A stream with most
// of its messages in one hour must still produce candidates from the whole
// night, or peak moment and the turn cannot be found at all.
func TestTemporalStratification(t *testing.T) {
	cfg := DefaultConfig()
	base := time.Date(2026, 9, 8, 19, 30, 0, 0, time.UTC)

	var cs []Candidate
	add := func(handle string, at time.Time, salienceFiller string) {
		cs = append(cs, Candidate{
			MessageID: int64(len(cs) + 1),
			Handle:    handle,
			AuthorKey: handle,
			Text:      salienceFiller,
			SentAt:    at,
			EchoCount: 1,
		})
	}
	// A hot hour of long, high-salience messages, and a thin tail of short ones
	// spread across the remaining two hours.
	for i := 0; i < 400; i++ {
		add(fmt.Sprintf("hot_%d", i), base.Add(30*time.Minute+time.Duration(i)*9*time.Second),
			strings.Repeat("a long enthusiastic message ", 4)+fmt.Sprintf("%d", i))
	}
	for i := 0; i < 60; i++ {
		add(fmt.Sprintf("quiet_%d", i), base.Add(90*time.Minute+time.Duration(i)*2*time.Minute),
			fmt.Sprintf("thanks %d", i))
	}
	for i := range cs {
		cs[i].Norm = Normalize(cs[i].Text)
	}

	// A budget tight enough that a global top-N would take only the hot hour.
	cfg.TokenBudget = 3000
	kept, drops := stageBudget(cs, SessionFacts{}, cfg)
	if len(drops) == 0 {
		t.Fatal("nothing was trimmed; the test budget is not tight enough to prove anything")
	}

	seen := map[int]int{}
	for _, c := range kept {
		seen[c.Bucket]++
	}
	for b := 0; b < cfg.Buckets; b++ {
		if seen[b] == 0 {
			t.Errorf("bucket %d has no candidates: %v", b, seen)
		}
	}
}
