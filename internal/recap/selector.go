// The seam that keeps this package offline.
//
// Everything above these two interfaces is pure Go over fixtures; everything
// below them is one file that talks to Anthropic. CLAUDE.md forbids a test that
// needs a live stream, and a test that needs a live model is the same mistake
// with a bigger bill.

package recap

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

// Usage is what one call cost. CostUSD is an estimate for the audit trail, not
// a bill; the client that made the call is the only thing that knows the price
// it was charged at.
type Usage struct {
	InputTokens         int     `json:"input_tokens"`
	OutputTokens        int     `json:"output_tokens"`
	CacheReadTokens     int     `json:"cache_read_tokens"`
	CacheCreationTokens int     `json:"cache_creation_tokens"`
	CostUSD             float64 `json:"cost_usd"`
}

// Add folds a second call's usage in. A recap makes two calls — the selection
// and the independent hostile read — and the recap row records the total.
func (u Usage) Add(v Usage) Usage {
	return Usage{
		InputTokens:         u.InputTokens + v.InputTokens,
		OutputTokens:        u.OutputTokens + v.OutputTokens,
		CacheReadTokens:     u.CacheReadTokens + v.CacheReadTokens,
		CacheCreationTokens: u.CacheCreationTokens + v.CacheCreationTokens,
		CostUSD:             u.CostUSD + v.CostUSD,
	}
}

// Selector makes the one batched selection call.
type Selector interface {
	Select(ctx context.Context, req Request) (Selection, Usage, error)
}

// HostileReader makes the independent second call over the chosen messages.
//
// It is a separate interface, not a second method on Selector, because the two
// calls must be independent: the point of the hostile read is that a fresh
// reader looks at each message ALONE, without the selection's reasoning in
// context to talk it into keeping something.
type HostileReader interface {
	Review(ctx context.Context, req ReviewRequest) (map[string]Verdict, Usage, error)
}

// --- recorded responses ---------------------------------------------------

// recordedSelection is one file in testdata/llm/.
//
// It is keyed by the SHA-256 of the candidate set it was recorded against.
// That is the whole point of the format: change the prefilter, and every
// recorded response MISSES LOUDLY instead of quietly validating a new candidate
// set against an answer given for an old one.
type recordedSelection struct {
	Note            string    `json:"note"`
	CandidateSetSHA string    `json:"candidate_set_sha256"`
	Selection       Selection `json:"selection"`
	Usage           Usage     `json:"usage"`
}

// recordedReview is one file in testdata/hostile/, keyed the same way.
type recordedReview struct {
	Note            string             `json:"note"`
	CandidateSetSHA string             `json:"candidate_set_sha256"`
	Verdicts        map[string]Verdict `json:"verdicts"`
	Usage           Usage              `json:"usage"`
}

// fixtureSelector replays a recorded selection.
type fixtureSelector struct {
	dir string
}

// NewFixtureSelector reads recorded selections from a directory. Exported so
// the pipeline can be driven end to end in a test with no network.
func NewFixtureSelector(dir string) Selector { return fixtureSelector{dir: dir} }

func (f fixtureSelector) Select(_ context.Context, req Request) (Selection, Usage, error) {
	want := hex.EncodeToString(req.CandidateSetSHA[:])

	var found recordedSelection
	err := eachFixture(f.dir, func(path string, raw []byte) (bool, error) {
		var rec recordedSelection
		if err := json.Unmarshal(raw, &rec); err != nil {
			return false, fmt.Errorf("recap: parsing %s: %w", path, err)
		}
		if rec.CandidateSetSHA != want {
			return false, nil
		}
		found = rec
		return true, nil
	})
	if err != nil {
		return Selection{}, Usage{}, err
	}
	if found.CandidateSetSHA == "" {
		return Selection{}, Usage{}, fmt.Errorf("%w: no file in %s recorded against candidate set %s",
			ErrFixtureMiss, f.dir, want)
	}
	if err := found.Selection.Validate(); err != nil {
		return Selection{}, Usage{}, err
	}
	return found.Selection, found.Usage, nil
}

// fixtureHostileReader replays a recorded hostile read.
type fixtureHostileReader struct {
	dir string
}

// NewFixtureHostileReader reads recorded verdicts from a directory.
func NewFixtureHostileReader(dir string) HostileReader { return fixtureHostileReader{dir: dir} }

func (f fixtureHostileReader) Review(_ context.Context, req ReviewRequest) (map[string]Verdict, Usage, error) {
	want := hex.EncodeToString(req.CandidateSetSHA[:])

	var found recordedReview
	err := eachFixture(f.dir, func(path string, raw []byte) (bool, error) {
		var rec recordedReview
		if err := json.Unmarshal(raw, &rec); err != nil {
			return false, fmt.Errorf("recap: parsing %s: %w", path, err)
		}
		if rec.CandidateSetSHA != want {
			return false, nil
		}
		found = rec
		return true, nil
	})
	if err != nil {
		return nil, Usage{}, err
	}
	if found.CandidateSetSHA == "" {
		return nil, Usage{}, fmt.Errorf("%w: no file in %s recorded against candidate set %s",
			ErrFixtureMiss, f.dir, want)
	}

	// A recorded verdict that does not cover everything under review is a miss
	// too. Defaulting the gap to "safe" would let a fixture that has fallen
	// behind the code wave a message through unreviewed.
	out := make(map[string]Verdict, len(req.Items))
	for _, item := range req.Items {
		v, ok := found.Verdicts[item.ID]
		if !ok {
			return nil, Usage{}, fmt.Errorf("%w: recorded review has no verdict for %s", ErrFixtureMiss, item.ID)
		}
		if err := v.validate(); err != nil {
			return nil, Usage{}, err
		}
		out[item.ID] = v
	}
	return out, found.Usage, nil
}

// eachFixture walks a fixture directory in a stable order, stopping when visit
// reports a match. Sorted so that two files recorded against one candidate set
// resolve to the same one on every run.
func eachFixture(dir string, visit func(path string, raw []byte) (bool, error)) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("recap: reading fixture directory %s: %w", dir, err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() && filepath.Ext(e.Name()) == ".json" {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)

	for _, name := range names {
		path := filepath.Join(dir, name)
		raw, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("recap: reading %s: %w", path, err)
		}
		done, err := visit(path, raw)
		if err != nil {
			return err
		}
		if done {
			return nil
		}
	}
	return nil
}
