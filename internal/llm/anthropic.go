package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"
)

// DefaultAnthropicModel is used when LLM_MODEL is unset.
const DefaultAnthropicModel = "claude-opus-5"

// anthropicClient calls the Claude Messages API through the official SDK,
// with structured output (output_config.format) constraining the answer
// to the schema.
type anthropicClient struct {
	model  string
	client anthropic.Client
}

func newAnthropic(cfg Config) (*anthropicClient, error) {
	if cfg.Model == "" {
		cfg.Model = DefaultAnthropicModel
	}
	opts := []option.RequestOption{option.WithRequestTimeout(cfg.Timeout), option.WithMaxRetries(1)}
	if cfg.APIKey != "" {
		opts = append(opts, option.WithAPIKey(cfg.APIKey))
	}
	if cfg.BaseURL != "" {
		opts = append(opts, option.WithBaseURL(cfg.BaseURL))
	}
	return &anthropicClient{model: cfg.Model, client: anthropic.NewClient(opts...)}, nil
}

func (c *anthropicClient) Describe() string { return "anthropic · " + c.model }

func (c *anthropicClient) Extract(ctx context.Context, req Request) (json.RawMessage, error) {
	resp, err := c.client.Messages.New(ctx, anthropic.MessageNewParams{
		Model:     anthropic.Model(c.model),
		MaxTokens: 16000,
		System:    []anthropic.TextBlockParam{{Text: req.System}},
		Messages: []anthropic.MessageParam{
			anthropic.NewUserMessage(anthropic.NewTextBlock(req.Prompt)),
		},
		OutputConfig: anthropic.OutputConfigParam{
			Format: anthropic.JSONOutputFormatParam{Schema: req.Schema},
		},
	})
	if err != nil {
		return nil, err
	}
	switch resp.StopReason {
	case anthropic.StopReasonRefusal:
		return nil, fmt.Errorf("%w: refused (%s)", ErrRefused, resp.StopDetails.Explanation)
	case anthropic.StopReasonMaxTokens:
		return nil, fmt.Errorf("%w: output hit the token limit", ErrRefused)
	}
	var text strings.Builder
	for _, block := range resp.Content {
		if t, ok := block.AsAny().(anthropic.TextBlock); ok {
			text.WriteString(t.Text)
		}
	}
	return jsonAnswer(text.String())
}
