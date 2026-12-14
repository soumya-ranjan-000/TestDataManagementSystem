package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// gemini speaks the Gemini API's generateContent with a JSON response
// schema (responseJsonSchema).
type gemini struct {
	cfg  Config
	http *http.Client
}

func newGemini(cfg Config) (*gemini, error) {
	if err := requireModel(cfg); err != nil {
		return nil, err
	}
	if cfg.APIKey == "" {
		return nil, fmt.Errorf("LLM_API_KEY is required for gemini")
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = "https://generativelanguage.googleapis.com"
	}
	return &gemini{cfg: cfg, http: &http.Client{Timeout: cfg.Timeout}}, nil
}

func (c *gemini) Describe() string { return "gemini · " + c.cfg.Model }

func (c *gemini) Extract(ctx context.Context, req Request) (json.RawMessage, error) {
	generation := map[string]any{
		"responseMimeType":   "application/json",
		"responseJsonSchema": req.Schema,
	}
	if c.cfg.Temperature != nil {
		generation["temperature"] = *c.cfg.Temperature
	}
	body := map[string]any{
		"systemInstruction": map[string]any{"parts": []map[string]string{{"text": req.System}}},
		"contents": []map[string]any{
			{"role": "user", "parts": []map[string]string{{"text": req.Prompt}}},
		},
		"generationConfig": generation,
	}
	var resp struct {
		Candidates []struct {
			FinishReason string `json:"finishReason"`
			Content      struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
		PromptFeedback struct {
			BlockReason string `json:"blockReason"`
		} `json:"promptFeedback"`
	}
	endpoint := c.cfg.BaseURL + "/v1beta/models/" + url.PathEscape(c.cfg.Model) + ":generateContent"
	if err := postJSON(ctx, c.http, endpoint, map[string]string{"x-goog-api-key": c.cfg.APIKey}, body, &resp); err != nil {
		return nil, err
	}
	if resp.PromptFeedback.BlockReason != "" {
		return nil, fmt.Errorf("%w: prompt blocked (%s)", ErrRefused, resp.PromptFeedback.BlockReason)
	}
	if len(resp.Candidates) == 0 {
		return nil, fmt.Errorf("%w: no candidates returned", ErrRefused)
	}
	cand := resp.Candidates[0]
	if cand.FinishReason != "" && cand.FinishReason != "STOP" {
		return nil, fmt.Errorf("%w: finish reason %s", ErrRefused, cand.FinishReason)
	}
	var text strings.Builder
	for _, p := range cand.Content.Parts {
		text.WriteString(p.Text)
	}
	return jsonAnswer(text.String())
}
