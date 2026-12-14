// Package llm is TDMS's provider-neutral door to a large language model.
// It does exactly one thing: send a system prompt, a user prompt and a JSON
// Schema, and hand back the model's JSON answer. Each adapter uses its
// provider's native structured-output feature so the answer is shaped by
// the schema, but callers must still validate it: local and OpenAI-
// compatible servers enforce schemas loosely.
package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

// Request is one structured-extraction call.
type Request struct {
	System     string
	Prompt     string
	SchemaName string
	Schema     map[string]any
}

// Client is one configured model.
type Client interface {
	// Extract returns the model's JSON answer to req.
	Extract(ctx context.Context, req Request) (json.RawMessage, error)
	// Describe names the provider and model, for the UI.
	Describe() string
}

// Config selects and configures a provider.
type Config struct {
	Provider string // openai, azure, anthropic, gemini, ollama
	Model    string
	APIKey   string
	BaseURL  string
	Timeout  time.Duration
	// Temperature, when set, is passed to providers that accept it.
	Temperature *float64
}

// ErrRefused means the model declined to answer or its output was cut off.
var ErrRefused = errors.New("the model did not return a complete answer")

// DefaultTimeout stays under the web server's 2-minute write timeout.
const DefaultTimeout = 90 * time.Second

// FromEnv builds a client from LLM_PROVIDER, LLM_MODEL, LLM_API_KEY,
// LLM_BASE_URL, LLM_TIMEOUT and LLM_TEMPERATURE. It returns nil, nil when
// LLM_PROVIDER is unset: the authoring tool then works as a manual form.
func FromEnv() (Client, error) {
	cfg := Config{
		Provider: strings.ToLower(strings.TrimSpace(os.Getenv("LLM_PROVIDER"))),
		Model:    strings.TrimSpace(os.Getenv("LLM_MODEL")),
		APIKey:   strings.TrimSpace(os.Getenv("LLM_API_KEY")),
		BaseURL:  strings.TrimRight(strings.TrimSpace(os.Getenv("LLM_BASE_URL")), "/"),
		Timeout:  DefaultTimeout,
	}
	if cfg.Provider == "" {
		return nil, nil
	}
	if raw := os.Getenv("LLM_TIMEOUT"); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil {
			return nil, fmt.Errorf("LLM_TIMEOUT: %w", err)
		}
		cfg.Timeout = d
	}
	if raw := os.Getenv("LLM_TEMPERATURE"); raw != "" {
		t, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return nil, fmt.Errorf("LLM_TEMPERATURE: %w", err)
		}
		cfg.Temperature = &t
	}
	return New(cfg)
}

// New builds a client for cfg.Provider.
func New(cfg Config) (Client, error) {
	if cfg.Timeout == 0 {
		cfg.Timeout = DefaultTimeout
	}
	switch cfg.Provider {
	case "openai", "azure":
		return newOpenAI(cfg)
	case "anthropic":
		return newAnthropic(cfg)
	case "gemini":
		return newGemini(cfg)
	case "ollama":
		return newOllama(cfg)
	default:
		return nil, fmt.Errorf("LLM_PROVIDER %q is not one of openai, azure, anthropic, gemini, ollama", cfg.Provider)
	}
}

// postJSON is the shared HTTP call for the hand-written adapters.
func postJSON(ctx context.Context, hc *http.Client, url string, headers map[string]string, reqBody, respBody any) error {
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(string(payload)))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 400 {
		return fmt.Errorf("LLM API error %d: %s", resp.StatusCode, truncate(string(raw), 500))
	}
	if err := json.Unmarshal(raw, respBody); err != nil {
		return fmt.Errorf("decoding LLM response: %w", err)
	}
	return nil
}

// jsonAnswer checks that a model's text answer is a JSON value.
func jsonAnswer(text string) (json.RawMessage, error) {
	text = strings.TrimSpace(text)
	// Some servers wrap JSON in a Markdown fence even in JSON mode.
	text = strings.TrimPrefix(text, "```json")
	text = strings.TrimPrefix(text, "```")
	text = strings.TrimSuffix(text, "```")
	text = strings.TrimSpace(text)
	if !json.Valid([]byte(text)) {
		return nil, fmt.Errorf("%w: answer is not valid JSON: %s", ErrRefused, truncate(text, 200))
	}
	return json.RawMessage(text), nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func requireModel(cfg Config) error {
	if cfg.Model == "" {
		return fmt.Errorf("LLM_MODEL is required for provider %s", cfg.Provider)
	}
	return nil
}
