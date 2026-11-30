package ai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type claudeFixtureTransport func(*http.Request) (*http.Response, error)

func (fn claudeFixtureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func TestClaudeStructuredExtractionRequest(t *testing.T) {
	finished := "end_turn"
	client, err := NewClaudeClient(ClaudeConfig{APIKey: "fixture", Model: "test-model"})
	if err != nil {
		t.Fatalf("NewClaudeClient: %v", err)
	}
	client.client.Transport = claudeFixtureTransport(func(req *http.Request) (*http.Response, error) {
		var payload claudeRequest
		if req.URL.String() != DefaultAnthropicBaseURL+claudeMessagesPath || req.Header.Get("x-api-key") != "fixture" ||
			json.NewDecoder(req.Body).Decode(&payload) != nil {
			t.Fatalf("invalid model request")
		}
		if payload.Output == nil || payload.Output.Format.Type != "json_schema" ||
			!json.Valid(payload.Output.Format.Schema) || payload.System != "instructions" ||
			len(payload.Messages) != 1 || payload.Messages[0].Content != `{"page_text":"Example offer from public page"}` {
			t.Fatalf("unexpected structured output payload: %+v", payload)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(
			`{"stop_reason":"` + finished + `","content":[{"type":"text","text":"{\"candidates\":[]}"}]}`))}, nil
	})
	raw, err := client.ExtractJSON(context.Background(), "instructions", "Example offer from public page", json.RawMessage(`{"type":"object"}`))
	if err != nil || string(raw) != `{"candidates":[]}` {
		t.Fatalf("unexpected structured model result: %s, %v", raw, err)
	}
	finished = "max_tokens"
	if _, err := client.ExtractJSON(context.Background(), "instructions", "Example offer from public page", json.RawMessage(`{"type":"object"}`)); !errors.Is(err, ErrInvalidResponse) {
		t.Fatalf("expected ErrInvalidResponse for truncated provider response, got %v", err)
	}
}

func TestClaudeSentinelErrors(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		want   error
	}{
		{"rate limited", http.StatusTooManyRequests, ErrRateLimited},
		{"upstream unavailable", http.StatusServiceUnavailable, ErrProviderUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, err := NewClaudeClient(ClaudeConfig{APIKey: "fixture", Model: "test-model"})
			if err != nil {
				t.Fatalf("NewClaudeClient: %v", err)
			}
			client.client.Transport = claudeFixtureTransport(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
			})
			_, err = client.ExtractJSON(context.Background(), "instructions", "page", json.RawMessage(`{"type":"object"}`))
			if !errors.Is(err, tc.want) {
				t.Fatalf("expected %v, got %v", tc.want, err)
			}
		})
	}
}

func TestClientConfigParsing(t *testing.T) {
	if _, err := NewClaudeClient(ClaudeConfig{Model: "claude-sonnet-4-6"}); err == nil {
		t.Fatal("expected error when Claude API key is missing")
	}
	if _, err := NewClaudeClient(ClaudeConfig{BaseURL: "not-a-url", APIKey: "k", Model: "m"}); err == nil {
		t.Fatal("expected error for invalid Claude base URL")
	}
	if _, err := NewJevClient(JevConfig{BaseURL: "not-a-url", APIKey: "k", Model: "jev-latest"}); err == nil {
		t.Fatal("expected error for invalid Jev base URL")
	}
	if _, err := NewJevClient(JevConfig{BaseURL: "https://api.typesafe.ai/v1", Model: "jev-latest"}); err == nil {
		t.Fatal("expected error when Jev API key is missing")
	}
}
