// THE ONLY FILE IN THIS REPOSITORY THAT IMPORTS THE ANTHROPIC SDK.
// TestOnlyAnthropicFileImportsTheSDK enforces it with `go list`.
//
// Everything else in the package works against the Selector and HostileReader
// interfaces, so the entire pipeline — prompt assembly, provenance, the hostile
// read, the page — is testable offline against testdata/. This file is written,
// compiled and vetted, and in this environment it is never called: there is no
// API key here, and the live test skips unless AFTERGLOW_LIVE_LLM=1.

package recap

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"
	"github.com/anthropics/anthropic-sdk-go/packages/param"
)

// SelectionModel is the model that generates recaps. Fixed by CLAUDE.md.
// Consult the /claude-api skill before changing it or the prices below.
const SelectionModel = "claude-sonnet-5"

// SelectionMaxTokens bounds the tool call. A selection is a few hundred tokens
// of ids and enums; 16k is room for adaptive thinking on top of that, and it is
// a ceiling rather than a target.
const SelectionMaxTokens = 16000

// Prices per million tokens. These populate recaps.cost_usd, which is an audit
// figure, not an invoice — nothing is billed from this number. Verify against
// the /claude-api skill rather than trusting the constants.
const (
	inputUSDPerMTok         = 3.00
	outputUSDPerMTok        = 15.00
	cacheCreationUSDPerMTok = 3.75
	cacheReadUSDPerMTok     = 0.30
)

// Client is the real Anthropic client.
type Client struct {
	messages *anthropic.MessageService
}

var (
	_ Selector      = (*Client)(nil)
	_ HostileReader = (*Client)(nil)
)

// NewClient builds the live client. An empty key is an error at construction
// rather than a 401 halfway through a recap.
func NewClient(apiKey string, opts ...option.RequestOption) (*Client, error) {
	if apiKey == "" {
		return nil, ErrNoAPIKey
	}
	sdk := anthropic.NewClient(append([]option.RequestOption{option.WithAPIKey(apiKey)}, opts...)...)
	return &Client{messages: &sdk.Messages}, nil
}

// Select makes the one batched selection call.
func (c *Client) Select(ctx context.Context, req Request) (Selection, Usage, error) {
	raw, usage, err := c.call(ctx, req.Model, req.MaxTokens, req.System, req.User, req.Tool)
	if err != nil {
		return Selection{}, usage, err
	}
	sel, err := DecodeSelection(raw)
	if err != nil {
		return Selection{}, usage, err
	}
	return sel, usage, nil
}

// Review makes the independent hostile-read call.
func (c *Client) Review(ctx context.Context, req ReviewRequest) (map[string]Verdict, Usage, error) {
	raw, usage, err := c.call(ctx, req.Model, req.MaxTokens, req.System, req.User, req.Tool)
	if err != nil {
		return nil, usage, err
	}
	verdicts, err := DecodeHostileRead(raw)
	if err != nil {
		return nil, usage, err
	}
	return verdicts, usage, nil
}

// call issues one forced-tool request and returns the tool input.
//
// Forced tool_choice, not structured outputs, and the difference is the point:
// naming the tool removes the TEXT CHANNEL ENTIRELY. The model cannot answer in
// prose because prose is not one of the shapes the response may take. Prefill
// would be the other way to constrain an answer and it is REMOVED on Sonnet 5 —
// sending a trailing assistant turn returns a 400 — so it is not used here.
func (c *Client) call(ctx context.Context, model string, maxTokens int, system []SystemBlock, user string, tool ToolSpec) (json.RawMessage, Usage, error) {
	resp, err := c.messages.New(ctx, anthropic.MessageNewParams{
		Model:     model,
		MaxTokens: int64(maxTokens),
		System:    systemBlocks(system),
		Messages:  []anthropic.MessageParam{anthropic.NewUserMessage(anthropic.NewTextBlock(user))},
		Tools:     []anthropic.ToolUnionParam{toolParam(tool)},
		// DisableParallelToolUse: exactly one call, so there is exactly one
		// selection. Two calls would be two recaps and no way to choose.
		ToolChoice: anthropic.ToolChoiceUnionParam{
			OfTool: &anthropic.ToolChoiceToolParam{
				Name:                   tool.Name,
				DisableParallelToolUse: param.NewOpt(true),
			},
		},
		// Adaptive thinking: the model decides how much reasoning a session
		// needs. A thin log needs none; a three-hour log with a genuine turn in
		// it needs some. Thinking blocks are read for nothing and never stored.
		Thinking: anthropic.ThinkingConfigParamUnion{
			OfAdaptive: &anthropic.ThinkingConfigAdaptiveParam{},
		},
	})
	if err != nil {
		return nil, Usage{}, fmt.Errorf("recap: calling %s: %w", model, err)
	}

	usage := Usage{
		InputTokens:         int(resp.Usage.InputTokens),
		OutputTokens:        int(resp.Usage.OutputTokens),
		CacheReadTokens:     int(resp.Usage.CacheReadInputTokens),
		CacheCreationTokens: int(resp.Usage.CacheCreationInputTokens),
	}
	usage.CostUSD = EstimateCostUSD(usage)

	// A truncated tool input is an INCOMPLETE SELECTION. It may well parse —
	// JSON that stops early usually does not, but a wall cut from eight entries
	// to five parses perfectly and is silently a worse page. Half a recap is
	// never published, so this is a hard failure before the input is even read.
	if resp.StopReason == anthropic.StopReasonMaxTokens {
		return nil, usage, fmt.Errorf("%w: stopped at %d output tokens", ErrTruncatedSelection, usage.OutputTokens)
	}

	var input json.RawMessage
	for _, block := range resp.Content {
		switch block.Type {
		case "text":
			// The forced tool is supposed to make this unreachable. If it is
			// reachable, the structural guarantee this whole design rests on is
			// not holding, and the safe response is to publish nothing. The
			// block itself is neither logged nor stored: it is model prose, and
			// model prose has no place anywhere near a recap.
			return nil, usage, ErrTextBlockReturned
		case "tool_use":
			if block.Name != tool.Name {
				return nil, usage, fmt.Errorf("%w: response called %q", ErrNoToolCall, block.Name)
			}
			if input != nil {
				return nil, usage, fmt.Errorf("%w: response called %s more than once", ErrNoToolCall, tool.Name)
			}
			input = block.Input
		}
		// thinking and redacted_thinking blocks are ignored on purpose. They
		// are reasoning, not output, and nothing here persists them.
	}
	if input == nil {
		return nil, usage, ErrNoToolCall
	}
	return input, usage, nil
}

func systemBlocks(blocks []SystemBlock) []anthropic.TextBlockParam {
	out := make([]anthropic.TextBlockParam, 0, len(blocks))
	for _, b := range blocks {
		p := anthropic.TextBlockParam{Text: b.Text}
		if b.CacheBreakpoint {
			p.CacheControl = anthropic.NewCacheControlEphemeralParam()
		}
		out = append(out, p)
	}
	return out
}

func toolParam(t ToolSpec) anthropic.ToolUnionParam {
	schema := SubmitRecapSchema()
	if t.Schema != nil {
		schema = t.Schema
	}
	props, _ := schema["properties"].(map[string]any)
	required, _ := schema["required"].([]string)

	return anthropic.ToolUnionParam{
		OfTool: &anthropic.ToolParam{
			Name:        t.Name,
			Description: param.NewOpt(t.Description),
			// Strict: the schema is validated server-side as well as here. Both,
			// not either: a strict tool is a promise, and DecodeSelection is the
			// part of it we can inspect.
			Strict: param.NewOpt(true),
			InputSchema: anthropic.ToolInputSchemaParam{
				Properties:  props,
				Required:    required,
				ExtraFields: map[string]any{"additionalProperties": false},
			},
		},
	}
}

// EstimateCostUSD prices one call's usage for the audit trail.
func EstimateCostUSD(u Usage) float64 {
	const perM = 1_000_000.0
	return float64(u.InputTokens)/perM*inputUSDPerMTok +
		float64(u.OutputTokens)/perM*outputUSDPerMTok +
		float64(u.CacheCreationTokens)/perM*cacheCreationUSDPerMTok +
		float64(u.CacheReadTokens)/perM*cacheReadUSDPerMTok
}
