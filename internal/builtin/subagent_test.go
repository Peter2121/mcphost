package builtin

import (
	"context"
	"os"
	"strings"
	"testing"

	"charm.land/fantasy"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcphost/internal/config"
)

type stubLanguageModel struct {
	providerID string
	modelID    string
}

func (m *stubLanguageModel) Generate(ctx context.Context, call fantasy.Call) (*fantasy.Response, error) {
	return &fantasy.Response{}, nil
}

func (m *stubLanguageModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	return nil, nil
}

func (m *stubLanguageModel) GenerateObject(ctx context.Context, call fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
	return &fantasy.ObjectResponse{}, nil
}

func (m *stubLanguageModel) StreamObject(ctx context.Context, call fantasy.ObjectCall) (fantasy.ObjectStreamResponse, error) {
	return nil, nil
}

func (m *stubLanguageModel) Provider() string {
	if m.providerID != "" {
		return m.providerID
	}
	return "stub"
}

func (m *stubLanguageModel) Model() string {
	if m.modelID != "" {
		return m.modelID
	}
	return "stub-model"
}

func TestSubAgentServerRegistry(t *testing.T) {
	registry := NewRegistry()

	servers := registry.ListServers()
	if !strings.Contains(strings.Join(servers, ","), "subagent") {
		t.Fatal("subagent server not found in registry")
	}

	wrapper, err := registry.CreateServer("subagent", map[string]any{}, &stubLanguageModel{}, &config.Config{})
	if err != nil {
		t.Fatalf("Failed to create subagent server through registry: %v", err)
	}

	if wrapper == nil || wrapper.GetServer() == nil {
		t.Fatal("Expected wrapped subagent server to be non-nil")
	}
}

func TestSubAgentRunReturnsStatusOnlyByDefault(t *testing.T) {
	t.Parallel()

	promptFile := t.TempDir() + "/subagent.md"
	if err := os.WriteFile(promptFile, []byte("# Child Prompt\nUse tools if needed.\n"), 0644); err != nil {
		t.Fatalf("Failed to write prompt file: %v", err)
	}

	defaults, err := parseSubAgentConfig(map[string]any{
		"prompt_file":   promptFile,
		"system_prompt": "Base guardrails",
		"max_steps":     4,
	})
	if err != nil {
		t.Fatalf("Failed to parse subagent config: %v", err)
	}

	var capturedPrompt string
	var capturedConfig *config.Config
	subAgent := &subAgentServer{
		modelString: "stub/stub-model",
		defaults:    defaults,
		hostConfig: &config.Config{
			Model: "stub/stub-model",
			MCPServers: map[string]config.MCPServerConfig{
				"subagent-default": {Type: "builtin", Name: "subagent"},
			},
		},
		runner: func(ctx context.Context, cfg *config.Config, prompt string) (string, error) {
			capturedConfig = cfg
			capturedPrompt = prompt
			return "Detailed child response", nil
		},
	}

	request := mcp.CallToolRequest{
		Params: mcp.CallToolParams{
			Name: "run",
			Arguments: map[string]any{
				"task":    "Inspect the workspace",
				"context": "Focus on Go files only.",
			},
		},
	}

	result, err := subAgent.executeRun(context.Background(), request)
	if err != nil {
		t.Fatalf("executeRun failed: %v", err)
	}

	if result.IsError {
		t.Fatal("Expected success result")
	}

	textContent, ok := mcp.AsTextContent(result.Content[0])
	if !ok {
		t.Fatal("Expected text tool result")
	}
	if textContent.Text != "success" {
		t.Fatalf("Expected status-only success output, got %q", textContent.Text)
	}

	if capturedConfig == nil {
		t.Fatal("Expected child config to be passed to runner")
	}
	for _, want := range []string{
		"Inspect the workspace",
		"Additional context:\nFocus on Go files only.",
	} {
		if !strings.Contains(capturedPrompt, want) {
			t.Fatalf("Expected prompt to contain %q, got %q", want, capturedPrompt)
		}
	}
	for _, want := range []string{"Base guardrails", "# Child Prompt"} {
		if !strings.Contains(capturedConfig.SystemPrompt, want) {
			t.Fatalf("Expected system prompt to contain %q, got %q", want, capturedConfig.SystemPrompt)
		}
	}
	if _, exists := capturedConfig.MCPServers["subagent-default"]; exists {
		t.Fatal("Expected subagent server to be removed from child config")
	}
}

func TestSubAgentRunCanReturnRequestedOutput(t *testing.T) {
	t.Parallel()

	var capturedPrompt string
	subAgent := &subAgentServer{
		modelString: "stub/stub-model",
		defaults:    subAgentConfig{MaxSteps: defaultSubAgentMaxSteps},
		hostConfig:  &config.Config{Model: "stub/stub-model"},
		runner: func(ctx context.Context, cfg *config.Config, prompt string) (string, error) {
			capturedPrompt = prompt
			return "{\"status\":\"ok\"}", nil
		},
	}

	request := mcp.CallToolRequest{
		Params: mcp.CallToolParams{
			Name: "run",
			Arguments: map[string]any{
				"task":                "Summarize the result",
				"output_instructions": "Return compact JSON only.",
			},
		},
	}

	result, err := subAgent.executeRun(context.Background(), request)
	if err != nil {
		t.Fatalf("executeRun failed: %v", err)
	}

	if result.IsError {
		t.Fatal("Expected success result")
	}

	textContent, ok := mcp.AsTextContent(result.Content[0])
	if !ok {
		t.Fatal("Expected text tool result")
	}
	if textContent.Text != "{\"status\":\"ok\"}" {
		t.Fatalf("Expected sub-agent response to be returned, got %q", textContent.Text)
	}
	if !strings.Contains(capturedPrompt, "Output requirements:\nReturn compact JSON only.") {
		t.Fatalf("Expected output instructions in prompt, got %q", capturedPrompt)
	}
}

func TestSubAgentRunReturnsFailureWithoutLeakingDetailsByDefault(t *testing.T) {
	t.Parallel()

	subAgent := &subAgentServer{
		modelString: "stub/stub-model",
		defaults:    subAgentConfig{MaxSteps: defaultSubAgentMaxSteps},
		hostConfig:  &config.Config{Model: "stub/stub-model"},
		runner: func(ctx context.Context, cfg *config.Config, prompt string) (string, error) {
			t.Fatal("runner should not be called when prompt file loading fails")
			return "", nil
		},
	}

	request := mcp.CallToolRequest{
		Params: mcp.CallToolParams{
			Name: "run",
			Arguments: map[string]any{
				"task":        "Do something",
				"prompt_file": "does-not-exist.md",
			},
		},
	}

	result, err := subAgent.executeRun(context.Background(), request)
	if err != nil {
		t.Fatalf("executeRun failed: %v", err)
	}

	if !result.IsError {
		t.Fatal("Expected error result")
	}

	textContent, ok := mcp.AsTextContent(result.Content[0])
	if !ok {
		t.Fatal("Expected text tool result")
	}
	if textContent.Text != "failure" {
		t.Fatalf("Expected default failure marker, got %q", textContent.Text)
	}
}
