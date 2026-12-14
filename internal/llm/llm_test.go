package llm

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

var schema = map[string]any{"type": "object", "properties": map[string]any{"ok": map[string]any{"type": "boolean"}},
	"required": []string{"ok"}, "additionalProperties": false}

var req = Request{System: "sys", Prompt: "hello", SchemaName: "probe", Schema: schema}

// server answers with resp and records the request path, headers and body.
func server(t *testing.T, resp string) (*httptest.Server, *http.Request, map[string]any) {
	t.Helper()
	var gotReq http.Request
	body := map[string]any{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotReq = *r
		json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(resp))
	}))
	t.Cleanup(srv.Close)
	return srv, &gotReq, body
}

func mustExtract(t *testing.T, c Client) {
	t.Helper()
	got, err := c.Extract(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != `{"ok":true}` {
		t.Fatalf("got %s", got)
	}
}

func dig(m map[string]any, keys ...string) any {
	var cur any = m
	for _, k := range keys {
		mm, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = mm[k]
	}
	return cur
}

func TestOpenAISendsStrictJSONSchema(t *testing.T) {
	srv, got, body := server(t, `{"choices":[{"finish_reason":"stop","message":{"content":"{\"ok\":true}"}}]}`)
	c, err := New(Config{Provider: "openai", Model: "m", APIKey: "k", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	mustExtract(t, c)
	if got.URL.Path != "/chat/completions" || got.Header.Get("Authorization") != "Bearer k" {
		t.Fatalf("path %s auth %q", got.URL.Path, got.Header.Get("Authorization"))
	}
	if dig(body, "response_format", "type") != "json_schema" || dig(body, "response_format", "json_schema", "strict") != true ||
		dig(body, "response_format", "json_schema", "schema", "type") != "object" {
		t.Fatalf("response_format not sent: %v", body["response_format"])
	}
	if _, ok := body["temperature"]; ok {
		t.Fatal("temperature sent although not configured")
	}
}

func TestAzureUsesAPIKeyHeader(t *testing.T) {
	srv, got, _ := server(t, `{"choices":[{"message":{"content":"{\"ok\":true}"}}]}`)
	c, _ := New(Config{Provider: "azure", Model: "m", APIKey: "k", BaseURL: srv.URL})
	mustExtract(t, c)
	if got.Header.Get("api-key") != "k" || got.Header.Get("Authorization") != "" {
		t.Fatalf("headers %v", got.Header)
	}
}

func TestOpenAIRefusalIsAnError(t *testing.T) {
	srv, _, _ := server(t, `{"choices":[{"message":{"content":"","refusal":"no"}}]}`)
	c, _ := New(Config{Provider: "openai", Model: "m", BaseURL: srv.URL})
	if _, err := c.Extract(context.Background(), req); !errors.Is(err, ErrRefused) {
		t.Fatalf("err = %v, want ErrRefused", err)
	}
}

func TestGeminiSendsResponseJSONSchema(t *testing.T) {
	srv, got, body := server(t, `{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"{\"ok\":"},{"text":"true}"}]}}]}`)
	c, err := New(Config{Provider: "gemini", Model: "gemini-x", APIKey: "k", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	mustExtract(t, c)
	if got.URL.Path != "/v1beta/models/gemini-x:generateContent" || got.Header.Get("x-goog-api-key") != "k" {
		t.Fatalf("path %s", got.URL.Path)
	}
	if dig(body, "generationConfig", "responseMimeType") != "application/json" ||
		dig(body, "generationConfig", "responseJsonSchema", "type") != "object" {
		t.Fatalf("generationConfig: %v", body["generationConfig"])
	}
}

func TestOllamaSendsFormatSchema(t *testing.T) {
	srv, got, body := server(t, "{\"done_reason\":\"stop\",\"message\":{\"content\":\"```json\\n{\\\"ok\\\":true}\\n```\"}}")
	c, err := New(Config{Provider: "ollama", Model: "llama", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	mustExtract(t, c)
	if got.URL.Path != "/api/chat" || dig(body, "format", "type") != "object" || body["stream"] != false ||
		dig(body, "options", "temperature") != 0.0 {
		t.Fatalf("path %s body %v", got.URL.Path, body)
	}
}

func TestAnthropicSendsOutputConfigFormat(t *testing.T) {
	srv, got, body := server(t, `{"id":"msg_1","type":"message","role":"assistant","model":"claude-opus-5",
		"content":[{"type":"text","text":"{\"ok\":true}"}],"stop_reason":"end_turn",
		"usage":{"input_tokens":1,"output_tokens":1}}`)
	c, err := New(Config{Provider: "anthropic", APIKey: "k", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	mustExtract(t, c)
	if got.URL.Path != "/v1/messages" || got.Header.Get("X-Api-Key") != "k" {
		t.Fatalf("path %s", got.URL.Path)
	}
	if body["model"] != DefaultAnthropicModel || dig(body, "output_config", "format", "type") != "json_schema" ||
		dig(body, "output_config", "format", "schema", "type") != "object" {
		t.Fatalf("body %v", body)
	}
}

func TestAnthropicRefusalIsAnError(t *testing.T) {
	srv, _, _ := server(t, `{"id":"msg_1","type":"message","role":"assistant","model":"m","content":[],
		"stop_reason":"refusal","usage":{"input_tokens":1,"output_tokens":0}}`)
	c, _ := New(Config{Provider: "anthropic", APIKey: "k", BaseURL: srv.URL})
	if _, err := c.Extract(context.Background(), req); !errors.Is(err, ErrRefused) {
		t.Fatalf("err = %v, want ErrRefused", err)
	}
}

func TestNewRejectsBadConfig(t *testing.T) {
	for _, cfg := range []Config{
		{Provider: "mystery", Model: "m"},
		{Provider: "openai"},
		{Provider: "azure", Model: "m"},
		{Provider: "gemini", Model: "m"},
	} {
		if _, err := New(cfg); err == nil {
			t.Errorf("config %+v accepted", cfg)
		}
	}
}

func TestFromEnvIsOffWithoutProvider(t *testing.T) {
	t.Setenv("LLM_PROVIDER", "")
	c, err := FromEnv()
	if c != nil || err != nil {
		t.Fatalf("got %v, %v", c, err)
	}
}
