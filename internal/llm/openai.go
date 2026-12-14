package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

// openAI speaks the Chat Completions API with a strict JSON-schema
// response_format. The same wire shape serves OpenAI, Azure OpenAI's v1
// endpoint, Groq, vLLM, LM Studio and Ollama's /v1 compatibility layer.
type openAI struct {
	cfg  Config
	http *http.Client
}

func newOpenAI(cfg Config) (*openAI, error) {
	if err := requireModel(cfg); err != nil {
		return nil, err
	}
	if cfg.BaseURL == "" {
		if cfg.Provider == "azure" {
			return nil, fmt.Errorf("LLM_BASE_URL is required for azure (e.g. https://<resource>.openai.azure.com/openai/v1)")
		}
		cfg.BaseURL = "https://api.openai.com/v1"
	}
	return &openAI{cfg: cfg, http: &http.Client{Timeout: cfg.Timeout}}, nil
}

func (c *openAI) Describe() string { return c.cfg.Provider + " · " + c.cfg.Model }

func (c *openAI) Extract(ctx context.Context, req Request) (json.RawMessage, error) {
	body := map[string]any{
		"model": c.cfg.Model,
		"messages": []map[string]string{
			{"role": "system", "content": req.System},
			{"role": "user", "content": req.Prompt},
		},
		"response_format": map[string]any{
			"type": "json_schema",
			"json_schema": map[string]any{
				"name":   req.SchemaName,
				"strict": true,
				"schema": req.Schema,
			},
		},
	}
	if c.cfg.Temperature != nil {
		body["temperature"] = *c.cfg.Temperature
	}
	headers := map[string]string{}
	if c.cfg.APIKey != "" {
		if c.cfg.Provider == "azure" {
			headers["api-key"] = c.cfg.APIKey
		} else {
			headers["Authorization"] = "Bearer " + c.cfg.APIKey
		}
	}
	var resp struct {
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Content string `json:"content"`
				Refusal string `json:"refusal"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := postJSON(ctx, c.http, c.cfg.BaseURL+"/chat/completions", headers, body, &resp); err != nil {
		return nil, err
	}
	if len(resp.Choices) == 0 {
		return nil, fmt.Errorf("%w: no choices returned", ErrRefused)
	}
	choice := resp.Choices[0]
	switch {
	case choice.Message.Refusal != "":
		return nil, fmt.Errorf("%w: %s", ErrRefused, choice.Message.Refusal)
	case choice.FinishReason == "length":
		return nil, fmt.Errorf("%w: output hit the token limit", ErrRefused)
	}
	return jsonAnswer(choice.Message.Content)
}
