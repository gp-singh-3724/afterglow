package recap

import (
	"cmp"
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// The cost cap, in code rather than in discipline.
const (
	// CandidateTokenBudget is what the candidate set may cost. Roughly 2,500
	// messages at ~70 bytes a line — a busy stream's 10k messages cut to a
	// quarter, which is the whole job of this file.
	CandidateTokenBudget = 50000

	// HardRequestCeiling is the ceiling for the request as a whole, candidates
	// plus prompt. Nothing may be sent above it, whatever a channel's config
	// says.
	HardRequestCeiling = 60000

	// MinCandidates and MinDistinctHandles are the floor below which we decline
	// instead of generating. A three-quote recap from a dead stream is sadder
	// than no recap; PROJECT.md flags exactly this as the product risk.
	MinCandidates      = 60
	MinDistinctHandles = 3

	// bytesPerToken is deliberately pessimistic. English prose runs about four
	// bytes per token; counting at 3.2 over-counts, so the estimate fails on
	// the safe side of the budget. It is never used to bill anything, only to
	// decide when to stop adding lines.
	bytesPerToken = 3.2
)

// WireLine is the exact byte form one candidate takes in the model request.
//
// It is the SAME serialiser BuildRequest sends, called from both places. That
// is not tidiness: the budget's only job is to decide when to stop adding
// lines, and a budget measured over a form nobody sends stops meaning anything
// the moment the two drift. They drifted once already -- the estimate was
// tab-separated while the request was JSON -- and a busy stream passed the trim
// and was then refused by HardRequestCeiling, which is a recap nobody gets.
//
// id is the "cN" label the request will carry. The budget does not know the
// final labels yet, so it charges the widest one; see candidateBytes.
func WireLine(id string, c Candidate) ([]byte, error) {
	return json.Marshal(candidateLine{
		ID:   id,
		T:    int(c.Offset.Seconds()),
		B:    c.Bucket,
		Who:  c.Handle,
		Echo: echoIfNotable(c.EchoCount),
		Text: c.Text,
	})
}

// EstimateTokens converts exact serialised bytes into a pessimistic token count.
func EstimateTokens(b []byte) int {
	return int(math.Ceil(float64(len(b)) / bytesPerToken))
}

// EstimateCandidateTokens is what the assembled request will cost: the fixed
// prompt overhead, one line per candidate, and one AUTHORS line per distinct
// handle in the set.
//
// All three terms are charged because HardRequestCeiling is checked over the
// assembled request. Charging only the candidate lines is what let a saturated
// set fit its own budget and then fail the ceiling.
func EstimateCandidateTokens(cs []Candidate, cfg Config) int {
	total := requestOverheadBytes()
	authors := map[string]bool{}
	for _, c := range cs {
		total += candidateBytes(c, cfg)
		if !authors[c.AuthorKey] {
			authors[c.AuthorKey] = true
			total += cfg.AuthorFactReserveBytes
		}
	}
	return int(math.Ceil(float64(total) / bytesPerToken))
}

// widestCandidateID is the longest id label BuildRequest can assign, so a line
// costed here is never cheaper than the line that is sent. Two bytes of
// pessimism per line beats an estimate that can come in under.
var widestCandidateID = "c" + strconv.Itoa(MaxCandidateID)

// candidateBytes is one candidate's cost: its serialised line plus the newline
// that separates it from the next.
//
// A message whose serialisation fails cannot be sent at all, and BuildRequest
// will refuse the whole request for it. Costing it at zero would let it into
// the kept set; costing it at its raw length keeps the estimate above the
// truth either way.
func candidateBytes(c Candidate, _ Config) int {
	line, err := WireLine(widestCandidateID, c)
	if err != nil {
		return len(c.Handle) + len(c.Text) + 64
	}
	return len(line) + 1
}

// requestOverheadBytes is everything BuildRequest sends that is neither a
// candidate line nor an author line: the global rules, the per-channel
// calibration block, the session line, the section headers and the tool schema.
//
// It is charged to the trim because the ceiling is checked over the whole
// request. Measured once from the real blocks rather than guessed, using the
// longest calibration branch, so it is an upper bound on any actual channel.
// TestRequestOverheadCoversTheRealRequest pins it against an assembled request.
var requestOverheadBytes = sync.OnceValue(func() int {
	n := len(globalRules)

	// The calibration block varies with the channel handle and the tier
	// sentence. The handle is bounded in practice and the branches differ by a
	// line, so the longest branch plus room for a long handle is the bound.
	longest := 0
	for _, tier := range []CorpusTier{TierNone, TierEmerging, TierMature} {
		block := calibrationBlock(
			ChannelFacts{Handle: strings.Repeat("h", 64), StreamsCaptured: 9999, Tier: tier},
			SessionBrief{Buckets: 99, TimingExact: false})
		if len(block) > longest {
			longest = len(block)
		}
	}
	n += longest

	// "SESSION\n", the session line, "\n\nAUTHORS\n", "\nCANDIDATES\n".
	n += 256

	schema, err := json.Marshal(ToolSpec{
		Name:        SubmitRecapToolName,
		Description: submitRecapDescription,
		Schema:      SubmitRecapSchema(),
	})
	if err == nil {
		n += len(schema)
	}
	return n
})

// --- S8 -------------------------------------------------------------------

// stageBudget assigns salience and temporal buckets, then trims to the token
// budget by taking from the buckets round-robin.
//
// The stratification is the point of the stage, not a refinement of it. A flat
// global top-N over a stream with eighty percent of its messages in one hour
// returns candidates covering that one hour, and "peak moment" and "the turn"
// become undetectable — two sections of the recap page simply cannot be
// generated. Round-robin over equal-duration buckets is what keeps the whole
// stream represented in the set the model reads.
//
// The kept set comes back in chronological order, because a chat log read out
// of order is a chat log the model cannot reason about.
func stageBudget(cs []Candidate, _ SessionFacts, cfg Config) ([]Candidate, []Drop) {
	assignSalience(cs, cfg)
	assignBuckets(cs, cfg)

	buckets := make([][]int, cfg.Buckets)
	for i := range cs {
		buckets[cs[i].Bucket] = append(buckets[cs[i].Bucket], i)
	}
	for b := range buckets {
		sortBySalience(cs, buckets[b])
	}

	taken := make([]bool, len(cs))
	// Seeded with the fixed prompt overhead, because the budget is a budget for
	// the REQUEST and the request carries several thousand tokens of rules and
	// tool schema whatever the candidate set looks like.
	totalBytes := requestOverheadBytes()
	authors := map[string]bool{}
	for progress := true; progress; {
		progress = false
		for b := range buckets {
			if len(buckets[b]) == 0 {
				continue
			}
			i := buckets[b][0]
			cost := candidateBytes(cs[i], cfg)
			// The first line from a handle drags that handle's AUTHORS entry in
			// with it. The standing was hoisted out of the message lines into
			// its own block, so it is a per-author cost, not a per-line one.
			newAuthor := !authors[cs[i].AuthorKey]
			if newAuthor {
				cost += cfg.AuthorFactReserveBytes
			}
			if int(math.Ceil(float64(totalBytes+cost)/bytesPerToken)) > cfg.TokenBudget {
				// This bucket's next line does not fit; another bucket's might,
				// so keep going rather than stopping the whole trim here.
				continue
			}
			buckets[b] = buckets[b][1:]
			taken[i] = true
			totalBytes += cost
			if newAuthor {
				authors[cs[i].AuthorKey] = true
			}
			progress = true
		}
	}

	kept := make([]Candidate, 0, len(cs))
	var drops []Drop
	for i, c := range cs {
		if !taken[i] {
			drops = append(drops, Drop{MessageID: c.MessageID, Reason: ReasonBudget})
			continue
		}
		kept = append(kept, c)
	}
	slices.SortStableFunc(kept, func(a, b Candidate) int {
		if a.SentAt.Equal(b.SentAt) {
			return cmp.Compare(a.MessageID, b.MessageID)
		}
		return a.SentAt.Compare(b.SentAt)
	})
	return kept, drops
}

// assignBuckets splits the session into cfg.Buckets equal-duration slices and
// records each candidate's offset from the first message.
//
// Equal duration, not equal count: buckets of equal count would follow the
// message rate and so could never reveal it, and the quiet stretch before an
// eruption is exactly what "the turn" is made of.
func assignBuckets(cs []Candidate, cfg Config) {
	if len(cs) == 0 {
		return
	}
	start, end := cs[0].SentAt, cs[0].SentAt
	for _, c := range cs {
		if c.SentAt.Before(start) {
			start = c.SentAt
		}
		if c.SentAt.After(end) {
			end = c.SentAt
		}
	}
	span := end.Sub(start)
	for i := range cs {
		cs[i].Offset = cs[i].SentAt.Sub(start)
		if span <= 0 {
			cs[i].Bucket = 0
			continue
		}
		b := int(int64(cfg.Buckets) * int64(cs[i].Offset) / int64(span))
		if b >= cfg.Buckets {
			b = cfg.Buckets - 1
		}
		cs[i].Bucket = b
	}
}

// assignSalience is this package's own ordering key: how much this message
// deserves the space it costs. It is not a sentiment score and it is not the
// relationship score — it folds the relationship score together with the two
// things the prefilter itself knows, length and echo count.
//
// Length appears here and only here. A one-word message is worth less of the
// budget than a sentence, but it is never dropped for being short: "ily" from a
// regular still outranks a stranger's paragraph once the author weight lands.
//
// Pure and idempotent, so a stage can call it without caring whether an earlier
// stage already did.
func assignSalience(cs []Candidate, cfg Config) {
	for i := range cs {
		c := &cs[i]
		length := math.Min(float64(len([]rune(c.Text)))/80, 1)
		echo := math.Min(math.Log1p(float64(c.EchoCount-1))/math.Log1p(50), 1)
		c.Salience = 1 +
			cfg.SalienceAuthorWeight*c.AuthorScore +
			cfg.SalienceLengthWeight*length +
			cfg.SalienceEchoWeight*echo
	}
}

// sortBySalience orders indices into cs by salience, most salient first, with
// ties broken by time and then by id so that the result is deterministic. A
// non-deterministic trim would make two runs over the same log produce two
// different recaps.
func sortBySalience(cs []Candidate, idx []int) {
	slices.SortStableFunc(idx, func(a, b int) int {
		if cs[a].Salience != cs[b].Salience {
			if cs[a].Salience > cs[b].Salience {
				return -1
			}
			return 1
		}
		if !cs[a].SentAt.Equal(cs[b].SentAt) {
			return cs[a].SentAt.Compare(cs[b].SentAt)
		}
		return cmp.Compare(cs[a].MessageID, cs[b].MessageID)
	})
}
