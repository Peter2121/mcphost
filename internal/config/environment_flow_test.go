package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/viper"
)

func TestEnvironmentVariableFlow(t *testing.T) {
	// Create a test config file that demonstrates the full flow
	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, "test-config.yaml")

	configContent := `
mcpServers:
  github:
    type: local
    command: ["docker", "run", "-i", "--rm", "-e", "GITHUB_PERSONAL_ACCESS_TOKEN=${env://GITHUB_TOKEN}", "ghcr.io/github/github-mcp-server"]
    environment:
      GITHUB_TOKEN: "${env://GITHUB_TOKEN}"
      DEBUG_MODE: "true"
      LOG_LEVEL: "${env://LOG_LEVEL:-info}"
`

	err := os.WriteFile(configPath, []byte(configContent), 0644)
	if err != nil {
		t.Fatalf("Failed to write test config: %v", err)
	}

	// Set environment variables
	_ = os.Setenv("GITHUB_TOKEN", "ghp_test_token_123")
	_ = os.Setenv("LOG_LEVEL", "debug")
	defer func() {
		_ = os.Unsetenv("GITHUB_TOKEN")
		_ = os.Unsetenv("LOG_LEVEL")
	}()

	// Step 1: Load config with environment substitution (simulating what happens in cmd/root.go)
	viper.Reset()
	rawContent, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("Failed to read config file: %v", err)
	}

	substituter := &EnvSubstituter{}
	processedContent, err := substituter.SubstituteEnvVars(string(rawContent))
	if err != nil {
		t.Fatalf("Environment substitution failed: %v", err)
	}

	// Verify substitution happened correctly
	if !strings.Contains(processedContent, "ghp_test_token_123") {
		t.Error("Environment substitution didn't replace GITHUB_TOKEN in command")
	}

	// Step 2: Parse with viper
	viper.SetConfigType("yaml")
	err = viper.ReadConfig(strings.NewReader(processedContent))
	if err != nil {
		t.Fatalf("Viper failed to read config: %v", err)
	}

	// Step 3: Load and validate config (which includes case fixing)
	config, err := LoadAndValidateConfig()
	if err != nil {
		t.Fatalf("Failed to load and validate config: %v", err)
	}

	// Step 4: Verify the final result
	githubServer, exists := config.MCPServers["github"]
	if !exists {
		t.Fatal("github server not found")
	}

	// Check command has substituted value
	expectedInCommand := "GITHUB_PERSONAL_ACCESS_TOKEN=ghp_test_token_123"
	found := slices.Contains(githubServer.Command, expectedInCommand)
	if !found {
		t.Errorf("Expected '%s' in command, got: %v", expectedInCommand, githubServer.Command)
	}

	// Check environment variables are uppercase after case fixing
	expectedEnv := map[string]string{
		"GITHUB_TOKEN": "ghp_test_token_123",
		"DEBUG_MODE":   "true",
		"LOG_LEVEL":    "debug",
	}

	for key, expectedValue := range expectedEnv {
		actualValue, exists := githubServer.Environment[key]
		if !exists {
			t.Errorf("Environment variable %s not found. Available: %+v", key, githubServer.Environment)
		} else if actualValue != expectedValue {
			t.Errorf("Environment variable %s: expected '%s', got '%s'", key, expectedValue, actualValue)
		}
	}

	// Verify no lowercase versions exist
	for key := range githubServer.Environment {
		if key != strings.ToUpper(key) && strings.Contains(key, "_") {
			t.Errorf("Found lowercase environment variable with underscore: %s", key)
		}
	}
}

func TestLoadAndValidateConfigPreservesHyphenatedKeys(t *testing.T) {
	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, "test-config.yaml")

	configContent := `
mcpServers:
  fs:
    type: builtin
    name: fs
model: "openai/gpt-4"
max-steps: 7
system-prompt: "You are a test prompt."
provider-api-key: "sk-test-key"
provider-url: "https://example.invalid/v1"
no-exit: true
max-tokens: 2048
top-p: 0.5
top-k: 12
stop-sequences: ["DONE"]
tls-skip-verify: true
`

	if err := os.WriteFile(configPath, []byte(configContent), 0644); err != nil {
		t.Fatalf("Failed to write test config: %v", err)
	}

	viper.Reset()
	rawContent, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("Failed to read config file: %v", err)
	}

	viper.SetConfigType("yaml")
	if err := viper.ReadConfig(strings.NewReader(string(rawContent))); err != nil {
		t.Fatalf("Viper failed to read config: %v", err)
	}

	cfg, err := LoadAndValidateConfig()
	if err != nil {
		t.Fatalf("Failed to load and validate config: %v", err)
	}

	if cfg.MaxSteps != 7 {
		t.Fatalf("Expected max-steps=7, got %d", cfg.MaxSteps)
	}
	if cfg.SystemPrompt != "You are a test prompt." {
		t.Fatalf("Expected system-prompt to be preserved, got %q", cfg.SystemPrompt)
	}
	if cfg.ProviderAPIKey != "sk-test-key" {
		t.Fatalf("Expected provider-api-key to be preserved, got %q", cfg.ProviderAPIKey)
	}
	if cfg.ProviderURL != "https://example.invalid/v1" {
		t.Fatalf("Expected provider-url to be preserved, got %q", cfg.ProviderURL)
	}
	if !cfg.NoExit {
		t.Fatal("Expected no-exit=true")
	}
	if cfg.MaxTokens != 2048 {
		t.Fatalf("Expected max-tokens=2048, got %d", cfg.MaxTokens)
	}
	if cfg.TopP == nil || *cfg.TopP != 0.5 {
		t.Fatalf("Expected top-p=0.5, got %#v", cfg.TopP)
	}
	if cfg.TopK == nil || *cfg.TopK != 12 {
		t.Fatalf("Expected top-k=12, got %#v", cfg.TopK)
	}
	if len(cfg.StopSequences) != 1 || cfg.StopSequences[0] != "DONE" {
		t.Fatalf("Expected stop-sequences to be preserved, got %#v", cfg.StopSequences)
	}
	if !cfg.TLSSkipVerify {
		t.Fatal("Expected tls-skip-verify=true")
	}
}
