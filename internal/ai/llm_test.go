package ai

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOpenAIRejectsInvalidToolCallIndex(t *testing.T) {
	for _, tc := range []struct {
		name  string
		index string
	}{
		{"negative", "-1"},
		{"huge", "99999999"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":` + tc.index + `,"id":"c1","function":{"name":"list_hosts","arguments":"{}"}}]}}]}` + "\n\ndata: [DONE]\n\n"))
			}))
			defer srv.Close()
			_, err := Complete(context.Background(), Config{
				Provider: ProviderOpenAI, BaseURL: srv.URL, Model: "test", APIKey: "sk-test",
			}, "sys", []Message{{Role: "user", Text: "hi"}}, nil, func(string) {})
			if err == nil || !strings.Contains(err.Error(), "invalid tool call index") {
				t.Fatalf("expected invalid tool call index error, got %v", err)
			}
		})
	}
}

func TestLLMClientDoesNotFollowRedirects(t *testing.T) {
	targetHit := false
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		targetHit = true
		w.WriteHeader(200)
	}))
	defer target.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer redirector.Close()

	_, err := Complete(context.Background(), Config{
		Provider: ProviderAnthropic, BaseURL: redirector.URL, Model: "claude-test", APIKey: "ant-secret-key",
	}, "sys", []Message{{Role: "user", Text: "hi"}}, nil, func(string) {})
	if err == nil {
		t.Fatal("expected error on redirect response")
	}
	if targetHit {
		t.Fatal("LLM HTTP client followed redirect and could leak API key")
	}
}
