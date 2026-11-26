package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"charm.land/fantasy"

	"github.com/mark3labs/mcphost/internal/models"
)

// fakeChatServer emulates an OpenAI-compatible /chat/completions endpoint
// (as served by llama.cpp) and records the last request body.
func fakeChatServer(t *testing.T, finishReason string) (*httptest.Server, func() map[string]any) {
	t.Helper()
	var mu sync.Mutex
	var last map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req map[string]any
		_ = json.Unmarshal(body, &req)
		mu.Lock()
		last = req
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"id":"x","object":"chat.completion","created":0,"model":"m",
			"choices":[{"index":0,"message":{"role":"assistant","content":"partial"},"finish_reason":%q}],
			"usage":{"prompt_tokens":10,"completion_tokens":7,"total_tokens":17}}`, finishReason)
	}))
	t.Cleanup(srv.Close)
	return srv, func() map[string]any {
		mu.Lock()
		defer mu.Unlock()
		return last
	}
}

func newTestAgent(t *testing.T, url string, cfg models.ProviderConfig) *Agent {
	t.Helper()
	// Isolate from the developer's real skill directories (~/.claude/skills etc.).
	t.Setenv("HOME", t.TempDir())
	cfg.ModelString = "openai/test-model"
	cfg.ProviderURL = url
	cfg.ProviderAPIKey = "test"
	a, err := NewAgent(context.Background(), &AgentConfig{ModelConfig: &cfg})
	if err != nil {
		t.Fatalf("NewAgent: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })
	return a
}

func TestGenerationParamsForwardedToProvider(t *testing.T) {
	srv, lastReq := fakeChatServer(t, "stop")
	temp, topP := float32(0.25), float32(0.5)
	a := newTestAgent(t, srv.URL, models.ProviderConfig{MaxTokens: 12345, Temperature: &temp, TopP: &topP})

	res, err := a.GenerateWithLoop(context.Background(),
		[]fantasy.Message{fantasy.NewUserMessage("hi")}, nil, nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("GenerateWithLoop: %v", err)
	}
	if err := TruncationError(res); err != nil {
		t.Fatalf("unexpected truncation error: %v", err)
	}

	req := lastReq()
	if got := req["max_tokens"]; got != float64(12345) {
		t.Errorf("max_tokens = %v, want 12345", got)
	}
	if got := req["temperature"]; got != float64(0.25) {
		t.Errorf("temperature = %v, want 0.25", got)
	}
	if got := req["top_p"]; got != float64(0.5) {
		t.Errorf("top_p = %v, want 0.5", got)
	}
}

func TestUnsetSamplingParamsNotSent(t *testing.T) {
	srv, lastReq := fakeChatServer(t, "stop")
	a := newTestAgent(t, srv.URL, models.ProviderConfig{})

	if _, err := a.GenerateWithLoop(context.Background(),
		[]fantasy.Message{fantasy.NewUserMessage("hi")}, nil, nil, nil, nil, nil); err != nil {
		t.Fatalf("GenerateWithLoop: %v", err)
	}
	req := lastReq()
	for _, k := range []string{"max_tokens", "temperature", "top_p"} {
		if _, ok := req[k]; ok {
			t.Errorf("%s sent although not configured: %v", k, req[k])
		}
	}
}

func TestTruncationErrorOnLengthFinish(t *testing.T) {
	srv, _ := fakeChatServer(t, "length")
	a := newTestAgent(t, srv.URL, models.ProviderConfig{MaxTokens: 7})

	res, err := a.GenerateWithLoop(context.Background(),
		[]fantasy.Message{fantasy.NewUserMessage("hi")}, nil, nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("GenerateWithLoop: %v", err)
	}
	if err := TruncationError(res); !errors.Is(err, ErrOutputTruncated) {
		t.Fatalf("TruncationError = %v, want ErrOutputTruncated", err)
	}
}
