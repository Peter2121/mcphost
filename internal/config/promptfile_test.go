package config

import "testing"

func TestParsePromptContentParsesFrontmatterAndPromptBody(t *testing.T) {
	t.Parallel()

	content := `---
model: "anthropic/test-model"
max-steps: 7
provider-url: "https://provider.example.test"
system-prompt: "Frontmatter guardrails"
mcpServers:
  todo:
    type: "builtin"
    name: "todo"
---
# Prompt Title

Use the configured tools.`

	promptConfig, err := ParsePromptContent(content)
	if err != nil {
		t.Fatalf("ParsePromptContent failed: %v", err)
	}

	if promptConfig.Model != "anthropic/test-model" {
		t.Fatalf("Expected model override, got %q", promptConfig.Model)
	}
	if promptConfig.MaxSteps != 7 {
		t.Fatalf("Expected max-steps=7, got %d", promptConfig.MaxSteps)
	}
	if promptConfig.ProviderURL != "https://provider.example.test" {
		t.Fatalf("Expected provider-url override, got %q", promptConfig.ProviderURL)
	}
	if promptConfig.SystemPrompt != "Frontmatter guardrails" {
		t.Fatalf("Expected system-prompt override, got %q", promptConfig.SystemPrompt)
	}
	if promptConfig.Prompt != "# Prompt Title\n\nUse the configured tools." {
		t.Fatalf("Expected prompt body to be preserved, got %q", promptConfig.Prompt)
	}
	if len(promptConfig.MCPServers) != 1 || promptConfig.MCPServers["todo"].Name != "todo" {
		t.Fatalf("Expected todo builtin MCP server, got %#v", promptConfig.MCPServers)
	}
}
