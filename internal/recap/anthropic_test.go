package recap

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/anthropics/anthropic-sdk-go/option"
)

// TestOnlyAnthropicFileImportsTheSDK is the containment check.
//
// The SDK is allowed in exactly one file. The moment a second package imports
// it, some code path that matters stops being testable without an API key, and
// the offline guarantee this whole package is built on quietly stops holding.
//
// `go list` is authoritative here in a way that grepping is not: it resolves
// what the compiler actually links, including transitively through a package
// that only pretends not to need it.
func TestOnlyAnthropicFileImportsTheSDK(t *testing.T) {
	const sdk = "github.com/anthropics/anthropic-sdk-go"

	cmd := exec.Command("go", "list", "-json", "./...")
	cmd.Dir = "../.."
	// No network under any circumstances, including from the test that checks
	// we do not need one.
	cmd.Env = append(os.Environ(), "GOPROXY=off", "GOFLAGS=-mod=mod")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}

	dec := json.NewDecoder(bytes.NewReader(out))
	var importers []string
	for {
		var pkg struct {
			ImportPath string
			Imports    []string
		}
		if err := dec.Decode(&pkg); err == io.EOF {
			break
		} else if err != nil {
			t.Fatalf("decoding go list output: %v", err)
		}
		for _, imp := range pkg.Imports {
			if imp == sdk || strings.HasPrefix(imp, sdk+"/") {
				importers = append(importers, pkg.ImportPath)
				break
			}
		}
	}

	const only = "github.com/gurpreetsingh/afterglow/internal/recap"
	if len(importers) != 1 || importers[0] != only {
		t.Fatalf("the SDK is imported by %v; only %s may import it", importers, only)
	}

	// And within that package, only anthropic.go and its test.
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
			continue
		}
		raw, err := os.ReadFile(e.Name())
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), sdk) {
			continue
		}
		if e.Name() != "anthropic.go" && e.Name() != "anthropic_test.go" {
			t.Errorf("%s imports the SDK; it belongs in anthropic.go alone", e.Name())
		}
	}
}

// stubTransport answers one canned response, so the response-handling rules can
// be tested without a key and without a network.
type stubTransport struct {
	status int
	body   string
}

func (s stubTransport) Do(*http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: s.status,
		Status:     http.StatusText(s.status),
		Body:       io.NopCloser(strings.NewReader(s.body)),
		Header:     http.Header{"Content-Type": []string{"application/json"}},
	}, nil
}

func stubClient(t *testing.T, body string) *Client {
	t.Helper()
	c, err := NewClient("test-key", option.WithHTTPClient(stubTransport{status: 200, body: body}), option.WithMaxRetries(0))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func messageJSON(stopReason string, content []map[string]any) string {
	raw, err := json.Marshal(map[string]any{
		"id": "msg_1", "type": "message", "role": "assistant", "model": SelectionModel,
		"content": content, "stop_reason": stopReason, "stop_sequence": nil,
		"usage": map[string]any{"input_tokens": 4000, "output_tokens": 300},
	})
	if err != nil {
		panic(err)
	}
	return string(raw)
}

// TestClientRefusesATruncatedSelection.
//
// A truncated tool input is an INCOMPLETE selection. A wall cut from eight
// entries to five parses perfectly and is silently a worse page, so the stop
// reason is checked before the input is even read. Half a recap is never
// published.
func TestClientRefusesATruncatedSelection(t *testing.T) {
	c := stubClient(t, messageJSON("max_tokens", []map[string]any{
		{"type": "tool_use", "id": "tu_1", "name": SubmitRecapToolName, "input": json.RawMessage(goodSelectionJSON())},
	}))
	if _, _, err := c.Select(t.Context(), Request{Model: SelectionModel, MaxTokens: 16000, Tool: ToolSpec{Name: SubmitRecapToolName}}); !errors.Is(err, ErrTruncatedSelection) {
		t.Fatalf("err = %v, want ErrTruncatedSelection", err)
	}
}

// TestClientRefusesATextBlock.
//
// Forcing the tool is supposed to remove the text channel entirely. If prose
// comes back anyway, the structural guarantee this design rests on is not
// holding, and the safe answer is to publish nothing. The block itself is
// neither logged nor stored.
func TestClientRefusesATextBlock(t *testing.T) {
	c := stubClient(t, messageJSON("tool_use", []map[string]any{
		{"type": "text", "text": "Here are the warmest messages from tonight!"},
		{"type": "tool_use", "id": "tu_1", "name": SubmitRecapToolName, "input": json.RawMessage(goodSelectionJSON())},
	}))
	_, _, err := c.Select(t.Context(), Request{Model: SelectionModel, MaxTokens: 16000, Tool: ToolSpec{Name: SubmitRecapToolName}})
	if !errors.Is(err, ErrTextBlockReturned) {
		t.Fatalf("err = %v, want ErrTextBlockReturned", err)
	}
	if strings.Contains(err.Error(), "warmest messages") {
		t.Fatal("the model's prose was copied into the error; it must not be persisted anywhere")
	}
}

// TestClientRefusesAResponseWithNoToolCall covers the forced-tool contract not
// being honoured.
func TestClientRefusesAResponseWithNoToolCall(t *testing.T) {
	c := stubClient(t, messageJSON("end_turn", []map[string]any{
		{"type": "thinking", "thinking": "considering the log", "signature": "sig"},
	}))
	if _, _, err := c.Select(t.Context(), Request{Model: SelectionModel, MaxTokens: 16000, Tool: ToolSpec{Name: SubmitRecapToolName}}); !errors.Is(err, ErrNoToolCall) {
		t.Fatalf("err = %v, want ErrNoToolCall", err)
	}
}

// TestClientIgnoresThinkingBlocks: reasoning is not output and nothing persists
// it, but its presence must not stop a good selection being read.
func TestClientIgnoresThinkingBlocks(t *testing.T) {
	c := stubClient(t, messageJSON("tool_use", []map[string]any{
		{"type": "thinking", "thinking": "weighing kai against the first-timer", "signature": "sig"},
		{"type": "tool_use", "id": "tu_1", "name": SubmitRecapToolName, "input": json.RawMessage(goodSelectionJSON())},
	}))
	sel, usage, err := c.Select(t.Context(), Request{Model: SelectionModel, MaxTokens: 16000, Tool: ToolSpec{Name: SubmitRecapToolName}})
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if sel.MessageOfTheNight.ID != "c1" {
		t.Errorf("decoded the wrong selection: %+v", sel)
	}
	if usage.InputTokens != 4000 || usage.CostUSD <= 0 {
		t.Errorf("usage was not recorded: %+v", usage)
	}
}

// TestNewClientRefusesAnEmptyKey: a missing key is an error at construction,
// not a 401 halfway through a recap.
func TestNewClientRefusesAnEmptyKey(t *testing.T) {
	if _, err := NewClient(""); !errors.Is(err, ErrNoAPIKey) {
		t.Fatalf("err = %v, want ErrNoAPIKey", err)
	}
}

// TestEstimateCostUSD pins the arithmetic, not the prices. The prices are an
// audit figure; consult the /claude-api skill before trusting them.
func TestEstimateCostUSD(t *testing.T) {
	got := EstimateCostUSD(Usage{InputTokens: 1_000_000, OutputTokens: 1_000_000})
	if want := inputUSDPerMTok + outputUSDPerMTok; got != want {
		t.Fatalf("got %v, want %v", got, want)
	}
	if EstimateCostUSD(Usage{}) != 0 {
		t.Fatal("a call that used nothing cost something")
	}
}

// TestLiveSelection is the only test in this repository that would touch the
// network, and it does not run. There is no API key in the development
// environment and CLAUDE.md forbids a test that needs a live source, so it is
// gated twice: on the flag and on the key.
func TestLiveSelection(t *testing.T) {
	if os.Getenv("AFTERGLOW_LIVE_LLM") != "1" {
		t.Skip("set AFTERGLOW_LIVE_LLM=1 and ANTHROPIC_API_KEY to exercise the real client")
	}
	key := os.Getenv("ANTHROPIC_API_KEY")
	if key == "" {
		t.Skip("no ANTHROPIC_API_KEY")
	}

	c, err := NewClient(key)
	if err != nil {
		t.Fatal(err)
	}
	fx := loadLLMFixture(t)
	sel, usage, err := c.Select(t.Context(), fx.Request)
	if err != nil {
		t.Fatalf("live selection: %v", err)
	}
	for _, id := range sel.ReturnedIDs() {
		if _, ok := fx.Request.Sent[id]; !ok {
			t.Errorf("the model returned %s, which was never sent", id)
		}
	}
	t.Logf("live selection cost about $%.4f", usage.CostUSD)
}

// TestClientReviewDecodesVerdicts covers the second call's own response
// handling, which shares the guards with the first but decodes a different
// tool.
func TestClientReviewDecodesVerdicts(t *testing.T) {
	c := stubClient(t, messageJSON("tool_use", []map[string]any{
		{"type": "tool_use", "id": "tu_1", "name": SubmitHostileReadToolName,
			"input": json.RawMessage(`{"verdicts":[{"id":"c1","verdict":"backhanded"},{"id":"c2","verdict":"safe"}]}`)},
	}))
	got, usage, err := c.Review(t.Context(), ReviewRequest{
		Model: SelectionModel, MaxTokens: 16000, Tool: ToolSpec{Name: SubmitHostileReadToolName},
	})
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if got["c1"] != VerdictBackhanded || got["c2"] != VerdictSafe {
		t.Fatalf("got %v", got)
	}
	if usage.OutputTokens != 300 {
		t.Errorf("usage was not recorded: %+v", usage)
	}
}
