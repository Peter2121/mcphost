package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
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
	// The fake server reports 7 output tokens = --max-tokens 7: the limit was hit.
	err = TruncationError(res)
	if !errors.Is(err, ErrOutputTruncated) || !errors.Is(err, ErrMaxTokensReached) {
		t.Fatalf("TruncationError = %v, want ErrMaxTokensReached", err)
	}
	if errors.Is(err, ErrContextFull) {
		t.Fatalf("TruncationError = %v, must not report a full context", err)
	}
}

// TestTruncationErrorContextFull covers llama.cpp's behaviour when the
// conversation fills the context window: finish reason "length" although the
// output stayed far below --max-tokens.
func TestTruncationErrorContextFull(t *testing.T) {
	srv, _ := fakeChatServer(t, "length")
	a := newTestAgent(t, srv.URL, models.ProviderConfig{MaxTokens: 58368})

	res, err := a.GenerateWithLoop(context.Background(),
		[]fantasy.Message{fantasy.NewUserMessage("hi")}, nil, nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("GenerateWithLoop: %v", err)
	}
	err = TruncationError(res)
	if !errors.Is(err, ErrOutputTruncated) || !errors.Is(err, ErrContextFull) {
		t.Fatalf("TruncationError = %v, want ErrContextFull", err)
	}
	if errors.Is(err, ErrMaxTokensReached) {
		t.Fatalf("TruncationError = %v, must not blame --max-tokens", err)
	}
	if strings.Contains(err.Error(), "increase --max-tokens") {
		t.Fatalf("message still advises --max-tokens: %v", err)
	}
}

func TestTruncationErrorCauses(t *testing.T) {
	result := func(finish fantasy.FinishReason, out int64, limit int) *GenerateWithLoopResult {
		return &GenerateWithLoopResult{
			FinalResponse:   &fantasy.Response{FinishReason: finish, Usage: fantasy.Usage{OutputTokens: out}},
			MaxOutputTokens: limit,
		}
	}
	tests := []struct {
		name      string
		res       *GenerateWithLoopResult
		want      error // nil: no error expected
		notWant   []error
		mentioned string
	}{
		{"not truncated", result(fantasy.FinishReasonStop, 100, 4096), nil, nil, ""},
		{"nil result", nil, nil, nil, ""},
		{"limit reached", result(fantasy.FinishReasonLength, 4096, 4096), ErrMaxTokensReached,
			[]error{ErrContextFull}, "increase --max-tokens"},
		{"context full", result(fantasy.FinishReasonLength, 1500, 58368), ErrContextFull,
			[]error{ErrMaxTokensReached}, "-c"},
		{"limit unknown", result(fantasy.FinishReasonLength, 1500, 0), ErrOutputTruncated,
			[]error{ErrMaxTokensReached, ErrContextFull}, "either --max-tokens or"},
		{"usage unknown", result(fantasy.FinishReasonLength, 0, 4096), ErrOutputTruncated,
			[]error{ErrMaxTokensReached, ErrContextFull}, "either --max-tokens or"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := TruncationError(tt.res)
			if tt.want == nil {
				if err != nil {
					t.Fatalf("TruncationError = %v, want nil", err)
				}
				return
			}
			if !errors.Is(err, tt.want) {
				t.Fatalf("TruncationError = %v, want %v", err, tt.want)
			}
			for _, nw := range tt.notWant {
				if errors.Is(err, nw) {
					t.Errorf("TruncationError = %v, must not match %v", err, nw)
				}
			}
			if !strings.Contains(err.Error(), tt.mentioned) {
				t.Errorf("message %q does not mention %q", err.Error(), tt.mentioned)
			}
		})
	}
}

func TestIsEmptyResponse(t *testing.T) {
	res := func(finish fantasy.FinishReason, content ...fantasy.Content) *GenerateWithLoopResult {
		return &GenerateWithLoopResult{FinalResponse: &fantasy.Response{
			FinishReason: finish, Content: content, Usage: fantasy.Usage{OutputTokens: 33553}}}
	}
	tests := []struct {
		name string
		res  *GenerateWithLoopResult
		want bool
	}{
		{"nil result", nil, false},
		{"answer text", res(fantasy.FinishReasonStop, fantasy.TextContent{Text: "done"}), false},
		{"tool call", res(fantasy.FinishReasonToolCalls, fantasy.ToolCallContent{ToolName: "write_file"}), false},
		{"reasoning only", res(fantasy.FinishReasonStop, fantasy.ReasoningContent{Text: "thinking"}), true},
		{"whitespace text", res(fantasy.FinishReasonStop, fantasy.TextContent{Text: " \n\t"}), true},
		{"no content", res(fantasy.FinishReasonStop), true},
		{"truncated is not empty", res(fantasy.FinishReasonLength, fantasy.ReasoningContent{Text: "x"}), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsEmptyResponse(tt.res); got != tt.want {
				t.Fatalf("IsEmptyResponse = %v, want %v", got, tt.want)
			}
			err := EmptyResponseError(tt.res)
			if tt.want != (err != nil) {
				t.Fatalf("EmptyResponseError = %v, want error: %v", err, tt.want)
			}
			if tt.want {
				if !errors.Is(err, ErrEmptyResponse) || !errors.Is(ResultError(tt.res), ErrEmptyResponse) {
					t.Errorf("error %v does not match ErrEmptyResponse", err)
				}
				for _, s := range []string{"33553 output tokens", "--retry-empty", "--reasoning-budget"} {
					if !strings.Contains(err.Error(), s) {
						t.Errorf("message %q does not mention %q", err.Error(), s)
					}
				}
			}
		})
	}
	// ResultError still reports truncation first.
	if err := ResultError(res(fantasy.FinishReasonLength)); !errors.Is(err, ErrOutputTruncated) {
		t.Errorf("ResultError on length = %v, want ErrOutputTruncated", err)
	}
}

func TestTrimEmptyAssistantTail(t *testing.T) {
	user := fantasy.NewUserMessage("task")
	call := fantasy.Message{Role: fantasy.MessageRoleAssistant,
		Content: []fantasy.MessagePart{fantasy.ToolCallPart{ToolCallID: "1", ToolName: "t"}}}
	tool := fantasy.Message{Role: fantasy.MessageRoleTool,
		Content: []fantasy.MessagePart{fantasy.ToolResultPart{ToolCallID: "1"}}}
	reasoningOnly := fantasy.Message{Role: fantasy.MessageRoleAssistant,
		Content: []fantasy.MessagePart{fantasy.ReasoningPart{Text: "x"}, fantasy.TextPart{Text: "  "}}}
	empty := fantasy.Message{Role: fantasy.MessageRoleAssistant}
	answer := fantasy.Message{Role: fantasy.MessageRoleAssistant,
		Content: []fantasy.MessagePart{&fantasy.TextPart{Text: "ok"}}}

	msgs := []fantasy.Message{user, call, tool, reasoningOnly, empty}
	got := TrimEmptyAssistantTail(msgs)
	if len(got) != 3 || got[2].Role != fantasy.MessageRoleTool {
		t.Fatalf("trimmed = %+v, want user, call, tool", got)
	}
	// Appending to the result must not overwrite the caller's slice.
	_ = append(got, fantasy.NewUserMessage("nudge"))
	if msgs[3].Role != fantasy.MessageRoleAssistant || len(msgs[3].Content) != 2 {
		t.Errorf("caller's slice modified: %+v", msgs[3])
	}

	for _, keep := range [][]fantasy.Message{{user, call}, {user, answer}, {user, tool}} {
		if got := TrimEmptyAssistantTail(keep); len(got) != len(keep) {
			t.Errorf("TrimEmptyAssistantTail(%+v) removed a message: %+v", keep, got)
		}
	}
}
