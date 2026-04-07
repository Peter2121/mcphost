package builtin

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"charm.land/fantasy"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcphost/internal/config"
	"github.com/mark3labs/mcphost/internal/subagentstats"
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
		runner: func(ctx context.Context, cfg *config.Config, prompt string) (string, *subagentstats.Payload, error) {
			capturedConfig = cfg
			capturedPrompt = prompt
			return "Detailed child response", nil, nil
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
		runner: func(ctx context.Context, cfg *config.Config, prompt string) (string, *subagentstats.Payload, error) {
			capturedPrompt = prompt
			return "{\"status\":\"ok\"}", nil, nil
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

func TestSubAgentRunLogsTaskLifecycle(t *testing.T) {
	t.Parallel()

	var logs []string
	subAgent := &subAgentServer{
		modelString: "stub/stub-model",
		defaults:    subAgentConfig{MaxSteps: defaultSubAgentMaxSteps},
		hostConfig:  &config.Config{Model: "stub/stub-model"},
		logf: func(format string, args ...any) {
			logs = append(logs, fmt.Sprintf(format, args...))
		},
		runner: func(ctx context.Context, cfg *config.Config, prompt string) (string, *subagentstats.Payload, error) {
			return "ok", nil, nil
		},
	}

	request := mcp.CallToolRequest{
		Params: mcp.CallToolParams{
			Name: "run",
			Arguments: map[string]any{
				"task": "Investigate why nested agents terminate unexpectedly and report the current status back to the caller.",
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

	if len(logs) != 2 {
		t.Fatalf("Expected two lifecycle log lines, got %d: %#v", len(logs), logs)
	}
	if !strings.Contains(logs[0], "[subagent] starting: Investigate why nested agents terminate unexpectedly") {
		t.Fatalf("Expected start log to summarize task, got %q", logs[0])
	}
	if !strings.Contains(logs[1], "[subagent] completed: Investigate why nested agents terminate unexpectedly") {
		t.Fatalf("Expected completion log to summarize task, got %q", logs[1])
	}
	if len(logs[0]) > len("[subagent] starting: ")+120 {
		t.Fatalf("Expected summarized task log to be truncated, got %q", logs[0])
	}
}

func TestSubAgentRunLogsTaskFailure(t *testing.T) {
	t.Parallel()

	var logs []string
	subAgent := &subAgentServer{
		modelString: "stub/stub-model",
		defaults:    subAgentConfig{MaxSteps: defaultSubAgentMaxSteps},
		hostConfig:  &config.Config{Model: "stub/stub-model"},
		logf: func(format string, args ...any) {
			logs = append(logs, fmt.Sprintf(format, args...))
		},
		runner: func(ctx context.Context, cfg *config.Config, prompt string) (string, *subagentstats.Payload, error) {
			return "", nil, fmt.Errorf("child exited early")
		},
	}

	request := mcp.CallToolRequest{
		Params: mcp.CallToolParams{
			Name: "run",
			Arguments: map[string]any{
				"task": "Inspect the workspace",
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

	if len(logs) != 2 {
		t.Fatalf("Expected two lifecycle log lines, got %d: %#v", len(logs), logs)
	}
	if !strings.Contains(logs[0], "[subagent] starting: Inspect the workspace") {
		t.Fatalf("Expected start log, got %q", logs[0])
	}
	if !strings.Contains(logs[1], "[subagent] failed: Inspect the workspace (child exited early)") {
		t.Fatalf("Expected failure log, got %q", logs[1])
	}
}

func TestSubAgentRunLoadsPromptDirectory(t *testing.T) {
	t.Parallel()

	promptDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(promptDir, "01-research.md"), []byte("Research rules"), 0644); err != nil {
		t.Fatalf("Failed to write research prompt: %v", err)
	}
	if err := os.Mkdir(filepath.Join(promptDir, "nested"), 0755); err != nil {
		t.Fatalf("Failed to create nested prompt directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(promptDir, "nested", "02-review.txt"), []byte("Review checklist"), 0644); err != nil {
		t.Fatalf("Failed to write review prompt: %v", err)
	}

	var capturedConfig *config.Config
	subAgent := &subAgentServer{
		modelString: "stub/stub-model",
		defaults: subAgentConfig{
			PromptPath:   promptDir,
			SystemPrompt: "Base guardrails",
			MaxSteps:     defaultSubAgentMaxSteps,
		},
		hostConfig: &config.Config{Model: "stub/stub-model"},
		runner: func(ctx context.Context, cfg *config.Config, prompt string) (string, *subagentstats.Payload, error) {
			capturedConfig = cfg
			return "ok", nil, nil
		},
	}

	request := mcp.CallToolRequest{
		Params: mcp.CallToolParams{
			Name: "run",
			Arguments: map[string]any{
				"task": "Inspect the workspace",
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
	if capturedConfig == nil {
		t.Fatal("Expected child config to be passed to runner")
	}

	for _, want := range []string{
		"Base guardrails",
		"Prompt file: 01-research.md",
		"Research rules",
		"Prompt file: nested/02-review.txt",
		"Review checklist",
	} {
		if !strings.Contains(capturedConfig.SystemPrompt, want) {
			t.Fatalf("Expected system prompt to contain %q, got %q", want, capturedConfig.SystemPrompt)
		}
	}

	if strings.Index(capturedConfig.SystemPrompt, "01-research.md") > strings.Index(capturedConfig.SystemPrompt, "nested/02-review.txt") {
		t.Fatalf("Expected prompt files to be loaded in sorted order, got %q", capturedConfig.SystemPrompt)
	}
}

func TestSubAgentRunResolvesRelativePromptFileWithinPromptPath(t *testing.T) {
	t.Parallel()

	promptDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(promptDir, "research.md"), []byte("Research rules"), 0644); err != nil {
		t.Fatalf("Failed to write research prompt: %v", err)
	}
	if err := os.WriteFile(filepath.Join(promptDir, "review.md"), []byte("Review checklist"), 0644); err != nil {
		t.Fatalf("Failed to write review prompt: %v", err)
	}

	var capturedConfig *config.Config
	subAgent := &subAgentServer{
		modelString: "stub/stub-model",
		defaults: subAgentConfig{
			PromptPath: promptDir,
			MaxSteps:   defaultSubAgentMaxSteps,
		},
		hostConfig: &config.Config{Model: "stub/stub-model"},
		runner: func(ctx context.Context, cfg *config.Config, prompt string) (string, *subagentstats.Payload, error) {
			capturedConfig = cfg
			return "ok", nil, nil
		},
	}

	request := mcp.CallToolRequest{
		Params: mcp.CallToolParams{
			Name: "run",
			Arguments: map[string]any{
				"task":        "Inspect the workspace",
				"prompt_file": "review.md",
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
	if capturedConfig == nil {
		t.Fatal("Expected child config to be passed to runner")
	}
	if !strings.Contains(capturedConfig.SystemPrompt, "Review checklist") {
		t.Fatalf("Expected review prompt content, got %q", capturedConfig.SystemPrompt)
	}
	if strings.Contains(capturedConfig.SystemPrompt, "Research rules") {
		t.Fatalf("Did not expect unrelated prompt content, got %q", capturedConfig.SystemPrompt)
	}
}

func TestSubAgentRunAppliesPromptFrontmatterOverrides(t *testing.T) {
	t.Parallel()

	promptFile := filepath.Join(t.TempDir(), "subagent.md")
	promptContent := `---
model: "frontmatter/custom-model"
max-steps: 7
provider-url: "https://provider.example.test"
mcpServers:
  todo:
    type: "builtin"
    name: "todo"
system-prompt: "Frontmatter guardrails"
---
# Child Prompt

Use only the configured todo server.`
	if err := os.WriteFile(promptFile, []byte(promptContent), 0644); err != nil {
		t.Fatalf("Failed to write prompt file: %v", err)
	}

	var capturedConfig *config.Config
	subAgent := &subAgentServer{
		modelString: "stub/stub-model",
		defaults: subAgentConfig{
			PromptFile:   promptFile,
			SystemPrompt: "Base guardrails",
			MaxSteps:     4,
		},
		hostConfig: &config.Config{
			Model:       "stub/stub-model",
			ProviderURL: "https://base.example.test",
			MCPServers: map[string]config.MCPServerConfig{
				"fs":               {Type: "builtin", Name: "fs"},
				"subagent-default": {Type: "builtin", Name: "subagent"},
			},
		},
		runner: func(ctx context.Context, cfg *config.Config, prompt string) (string, *subagentstats.Payload, error) {
			capturedConfig = cfg
			return "ok", nil, nil
		},
	}

	request := mcp.CallToolRequest{
		Params: mcp.CallToolParams{
			Name: "run",
			Arguments: map[string]any{
				"task": "Inspect the workspace",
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
	if capturedConfig == nil {
		t.Fatal("Expected child config to be passed to runner")
	}

	if capturedConfig.Model != "frontmatter/custom-model" {
		t.Fatalf("Expected frontmatter model override, got %q", capturedConfig.Model)
	}
	if capturedConfig.MaxSteps != 7 {
		t.Fatalf("Expected frontmatter max-steps override, got %d", capturedConfig.MaxSteps)
	}
	if capturedConfig.ProviderURL != "https://provider.example.test" {
		t.Fatalf("Expected frontmatter provider-url override, got %q", capturedConfig.ProviderURL)
	}
	for _, want := range []string{"Base guardrails", "Frontmatter guardrails", "# Child Prompt"} {
		if !strings.Contains(capturedConfig.SystemPrompt, want) {
			t.Fatalf("Expected system prompt to contain %q, got %q", want, capturedConfig.SystemPrompt)
		}
	}
	if len(capturedConfig.MCPServers) != 1 {
		t.Fatalf("Expected frontmatter MCP servers to replace inherited ones, got %#v", capturedConfig.MCPServers)
	}
	todoServer, exists := capturedConfig.MCPServers["todo"]
	if !exists || todoServer.Name != "todo" {
		t.Fatalf("Expected todo MCP server from frontmatter, got %#v", capturedConfig.MCPServers)
	}
	if _, exists := capturedConfig.MCPServers["subagent-default"]; exists {
		t.Fatalf("Expected subagent server to be removed from child config, got %#v", capturedConfig.MCPServers)
	}
}

func TestSubAgentRunAcceptsConfigOnlyPromptFilesInPromptPath(t *testing.T) {
	t.Parallel()

	promptDir := t.TempDir()
	configOnlyPrompt := `---
model: "frontmatter/config-only-model"
mcpServers:
  todo:
    type: "builtin"
    name: "todo"
---`
	if err := os.WriteFile(filepath.Join(promptDir, "01-config.md"), []byte(configOnlyPrompt), 0644); err != nil {
		t.Fatalf("Failed to write config-only prompt file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(promptDir, "02-instructions.md"), []byte("Prompt instructions"), 0644); err != nil {
		t.Fatalf("Failed to write instructions prompt file: %v", err)
	}

	var capturedConfig *config.Config
	subAgent := &subAgentServer{
		modelString: "stub/stub-model",
		defaults: subAgentConfig{
			PromptPath: promptDir,
			MaxSteps:   defaultSubAgentMaxSteps,
		},
		hostConfig: &config.Config{
			Model: "stub/stub-model",
			MCPServers: map[string]config.MCPServerConfig{
				"fs": {Type: "builtin", Name: "fs"},
			},
		},
		runner: func(ctx context.Context, cfg *config.Config, prompt string) (string, *subagentstats.Payload, error) {
			capturedConfig = cfg
			return "ok", nil, nil
		},
	}

	request := mcp.CallToolRequest{
		Params: mcp.CallToolParams{
			Name: "run",
			Arguments: map[string]any{
				"task": "Inspect the workspace",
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
	if capturedConfig == nil {
		t.Fatal("Expected child config to be passed to runner")
	}
	if capturedConfig.Model != "frontmatter/config-only-model" {
		t.Fatalf("Expected config-only prompt file to override model, got %q", capturedConfig.Model)
	}
	if len(capturedConfig.MCPServers) != 1 || capturedConfig.MCPServers["todo"].Name != "todo" {
		t.Fatalf("Expected config-only prompt file to replace MCP servers, got %#v", capturedConfig.MCPServers)
	}
	if !strings.Contains(capturedConfig.SystemPrompt, "Prompt file: 02-instructions.md") {
		t.Fatalf("Expected prompt instructions to remain in the system prompt, got %q", capturedConfig.SystemPrompt)
	}
}

func TestSubAgentRunReturnsFailureWithoutLeakingDetailsByDefault(t *testing.T) {
	t.Parallel()

	subAgent := &subAgentServer{
		modelString: "stub/stub-model",
		defaults:    subAgentConfig{MaxSteps: defaultSubAgentMaxSteps},
		hostConfig:  &config.Config{Model: "stub/stub-model"},
		runner: func(ctx context.Context, cfg *config.Config, prompt string) (string, *subagentstats.Payload, error) {
			t.Fatal("runner should not be called when prompt file loading fails")
			return "", nil, nil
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

func TestParseSubAgentConfigAcceptsPromptPath(t *testing.T) {
	t.Parallel()

	cfg, err := parseSubAgentConfig(map[string]any{
		"prompt_path": "./prompts/subagents",
		"max_steps":   4,
	})
	if err != nil {
		t.Fatalf("Failed to parse subagent config: %v", err)
	}
	if cfg.PromptPath != "./prompts/subagents" {
		t.Fatalf("Expected prompt_path to be parsed, got %q", cfg.PromptPath)
	}
	if cfg.MaxSteps != 4 {
		t.Fatalf("Expected max_steps to be parsed, got %d", cfg.MaxSteps)
	}
}
