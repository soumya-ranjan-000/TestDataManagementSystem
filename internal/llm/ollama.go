package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

// ollama speaks Ollama's native /api/chat, passing the JSON Schema as
// `format` so a local model's output is constrained to it. Nothing leaves
// the machine the model runs on.
type ollama struct {
	cfg  Config
	http *http.Client
}

func newOllama(cfg Config) (*ollama, error) {
	if err := requireModel(cfg); err != nil {
		return nil, err
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = "http://localhost:11434"
	}
	if cfg.Temperature == nil {
		zero := 0.0
		cfg.Temperature = &zero
	}
	return &ollama{cfg: cfg, http: &http.Client{Timeout: cfg.Timeout}}, nil
}

func (c *ollama) Describe() string { return "ollama · " + c.cfg.Model }

func (c *ollama) Extract(ctx context.Context, req Request) (json.RawMessage, error) {
	body := map[string]any{
		"model": c.cfg.Model,
		"messages": []map[string]string{
			{"role": "system", "content": req.System},
			{"role": "user", "content": req.Prompt},
		},
		"format":  req.Schema,
		"stream":  false,
		"options": map[string]any{"temperature": *c.cfg.Temperature},
	}
	headers := map[string]string{}
	if c.cfg.APIKey != "" {
		headers["Authorization"] = "Bearer " + c.cfg.APIKey
	}
	var resp struct {
		DoneReason string `json:"done_reason"`
		Message    struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	if err := postJSON(ctx, c.http, c.cfg.BaseURL+"/api/chat", headers, body, &resp); err != nil {
		return nil, err
	}
	if resp.DoneReason == "length" {
		return nil, fmt.Errorf("%w: output hit the token limit", ErrRefused)
	}
	return jsonAnswer(resp.Message.Content)
}
