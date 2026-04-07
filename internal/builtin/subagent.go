package builtin

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"charm.land/fantasy"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"github.com/mark3labs/mcphost/internal/config"
)

const defaultSubAgentMaxSteps = 10

type subAgentConfig struct {
	PromptFile   string
	SystemPrompt string
	MaxSteps     int
}

type subAgentServer struct {
	modelString string
	hostConfig  *config.Config
	defaults    subAgentConfig
	runner      subAgentRunner
}

type subAgentRunner func(ctx context.Context, cfg *config.Config, prompt string) (string, error)

// NewSubAgentServer creates a builtin MCP server that can run nested mcphost agents
// with a fresh prompt context and an optional markdown preprompt file.
func NewSubAgentServer(options map[string]any, model fantasy.LanguageModel, hostConfig *config.Config) (*server.MCPServer, error) {
	defaults, err := parseSubAgentConfig(options)
	if err != nil {
		return nil, err
	}

	if hostConfig == nil {
		hostConfig = &config.Config{MCPServers: map[string]config.MCPServerConfig{}}
	}

	subAgent := &subAgentServer{
		modelString: deriveModelString(hostConfig, model),
		hostConfig:  hostConfig,
		defaults:    defaults,
		runner:      runSubAgentProcess,
	}

	if subAgent.modelString == "" {
		return nil, fmt.Errorf("subagent server requires an active model")
	}

	s := server.NewMCPServer("subagent-server", "1.0.0", server.WithToolCapabilities(true))

	runTool := mcp.NewTool("run",
		mcp.WithDescription(subAgentDescription),
		mcp.WithString("task",
			mcp.Required(),
			mcp.Description("The task for the sub-agent to execute"),
		),
		mcp.WithString("context",
			mcp.Description("Optional extra task context appended to the sub-agent prompt"),
		),
		mcp.WithString("prompt_file",
			mcp.Description("Optional markdown file path used as the sub-agent preprompt. Overrides the server default for this call"),
		),
		mcp.WithString("system_prompt_append",
			mcp.Description("Optional extra system prompt text appended after the preprompt file"),
		),
		mcp.WithBoolean("include_response",
			mcp.Description("When true, return the sub-agent's final response instead of only success/failure"),
		),
		mcp.WithString("output_instructions",
			mcp.Description("Optional output-format instructions for the sub-agent. Setting this also enables include_response"),
		),
		mcp.WithNumber("max_steps",
			mcp.Description("Optional maximum number of tool-use steps for this run"),
			mcp.Min(1),
		),
	)

	s.AddTool(runTool, subAgent.executeRun)

	return s, nil
}

func (s *subAgentServer) executeRun(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	task, err := request.RequireString("task")
	if err != nil {
		return mcp.NewToolResultError("task parameter is required and must be a string"), nil
	}

	contextText := strings.TrimSpace(request.GetString("context", ""))
	promptFile := strings.TrimSpace(request.GetString("prompt_file", s.defaults.PromptFile))
	systemPromptAppend := strings.TrimSpace(request.GetString("system_prompt_append", ""))
	outputInstructions := strings.TrimSpace(request.GetString("output_instructions", ""))
	includeResponse := request.GetBool("include_response", false) || outputInstructions != ""

	maxSteps := s.defaults.effectiveMaxSteps()
	if override := int(request.GetFloat("max_steps", 0)); override > 0 {
		maxSteps = override
	}

	systemPrompt, err := s.buildSystemPrompt(promptFile, systemPromptAppend)
	if err != nil {
		return s.failureResult(err, includeResponse), nil
	}

	childConfig, err := s.buildChildConfig(systemPrompt, maxSteps)
	if err != nil {
		return s.failureResult(err, includeResponse), nil
	}

	responseText, err := s.runner(ctx, childConfig, buildSubAgentPrompt(task, contextText, outputInstructions))
	if err != nil {
		return s.failureResult(fmt.Errorf("sub-agent execution failed: %w", err), includeResponse), nil
	}

	if includeResponse {
		return withSubAgentMeta(mcp.NewToolResultText(responseText), "success", responseText), nil
	}

	return withSubAgentMeta(mcp.NewToolResultText("success"), "success", responseText), nil
}

func (s *subAgentServer) buildSystemPrompt(promptFile string, systemPromptAppend string) (string, error) {
	var sections []string

	if s.defaults.SystemPrompt != "" {
		sections = append(sections, strings.TrimSpace(s.defaults.SystemPrompt))
	}

	if promptFile != "" {
		content, err := os.ReadFile(promptFile)
		if err != nil {
			return "", fmt.Errorf("failed to read prompt_file %q: %w", promptFile, err)
		}
		sections = append(sections, strings.TrimSpace(string(content)))
	}

	if systemPromptAppend != "" {
		sections = append(sections, systemPromptAppend)
	}

	return joinPromptSections(sections...), nil
}

func (s *subAgentServer) buildChildConfig(systemPrompt string, maxSteps int) (*config.Config, error) {
	encoded, err := json.Marshal(s.hostConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to clone host config: %w", err)
	}

	var childConfig config.Config
	if err := json.Unmarshal(encoded, &childConfig); err != nil {
		return nil, fmt.Errorf("failed to decode cloned host config: %w", err)
	}

	if childConfig.MCPServers == nil {
		childConfig.MCPServers = make(map[string]config.MCPServerConfig)
	}

	for serverName, serverConfig := range childConfig.MCPServers {
		if serverConfig.GetTransportType() == "inprocess" && serverConfig.Name == "subagent" {
			delete(childConfig.MCPServers, serverName)
		}
	}

	childConfig.SystemPrompt = systemPrompt
	childConfig.Prompt = ""
	childConfig.MaxSteps = maxSteps
	childConfig.Model = s.modelString
	childConfig.NoExit = false
	childConfig.Debug = false
	streamDisabled := false
	childConfig.Stream = &streamDisabled

	return &childConfig, nil
}

func (s *subAgentServer) failureResult(err error, includeResponse bool) *mcp.CallToolResult {
	message := "failure"
	if includeResponse {
		message = fmt.Sprintf("failure: %v", err)
	}

	return withSubAgentMeta(mcp.NewToolResultError(message), "failure", err.Error())
}

func withSubAgentMeta(result *mcp.CallToolResult, status string, detail string) *mcp.CallToolResult {
	result.Meta = &mcp.Meta{
		AdditionalFields: map[string]any{
			"status": status,
			"detail": detail,
		},
	}
	return result
}

func buildSubAgentPrompt(task string, contextText string, outputInstructions string) string {
	sections := []string{strings.TrimSpace(task)}
	if contextText != "" {
		sections = append(sections, "Additional context:\n"+contextText)
	}
	if outputInstructions != "" {
		sections = append(sections, "Output requirements:\n"+outputInstructions)
	}

	return joinPromptSections(sections...)
}

func joinPromptSections(parts ...string) string {
	filtered := make([]string, 0, len(parts))
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed != "" {
			filtered = append(filtered, trimmed)
		}
	}

	return strings.Join(filtered, "\n\n")
}

func parseSubAgentConfig(options map[string]any) (subAgentConfig, error) {
	cfg := subAgentConfig{
		MaxSteps: defaultSubAgentMaxSteps,
	}

	if options == nil {
		return cfg, nil
	}

	if promptFile, ok := options["prompt_file"]; ok {
		value, ok := promptFile.(string)
		if !ok {
			return subAgentConfig{}, fmt.Errorf("prompt_file must be a string")
		}
		cfg.PromptFile = strings.TrimSpace(value)
	}

	if systemPrompt, ok := options["system_prompt"]; ok {
		value, ok := systemPrompt.(string)
		if !ok {
			return subAgentConfig{}, fmt.Errorf("system_prompt must be a string")
		}
		cfg.SystemPrompt = strings.TrimSpace(value)
	}

	if maxSteps, ok := options["max_steps"]; ok {
		value, err := parsePositiveInt(maxSteps, "max_steps")
		if err != nil {
			return subAgentConfig{}, err
		}
		cfg.MaxSteps = value
	}

	return cfg, nil
}

func (c subAgentConfig) effectiveMaxSteps() int {
	if c.MaxSteps > 0 {
		return c.MaxSteps
	}
	return defaultSubAgentMaxSteps
}

func parsePositiveInt(value any, field string) (int, error) {
	switch v := value.(type) {
	case int:
		if v < 1 {
			return 0, fmt.Errorf("%s must be at least 1", field)
		}
		return v, nil
	case int32:
		if v < 1 {
			return 0, fmt.Errorf("%s must be at least 1", field)
		}
		return int(v), nil
	case int64:
		if v < 1 {
			return 0, fmt.Errorf("%s must be at least 1", field)
		}
		return int(v), nil
	case float64:
		if v < 1 || v != float64(int(v)) {
			return 0, fmt.Errorf("%s must be a positive integer", field)
		}
		return int(v), nil
	default:
		return 0, fmt.Errorf("%s must be a positive integer", field)
	}
}

func deriveModelString(hostConfig *config.Config, model fantasy.LanguageModel) string {
	if hostConfig != nil && strings.TrimSpace(hostConfig.Model) != "" {
		return strings.TrimSpace(hostConfig.Model)
	}
	if model == nil {
		return ""
	}

	provider := strings.TrimSpace(model.Provider())
	modelName := strings.TrimSpace(model.Model())
	if provider == "" || modelName == "" {
		return ""
	}

	return provider + "/" + modelName
}

func runSubAgentProcess(ctx context.Context, cfg *config.Config, prompt string) (string, error) {
	configFile, err := os.CreateTemp("", "mcphost-subagent-*.json")
	if err != nil {
		return "", fmt.Errorf("failed to create temporary config: %w", err)
	}
	configPath := configFile.Name()
	defer func() {
		_ = configFile.Close()
		_ = os.Remove(configPath)
	}()

	encodedConfig, err := json.Marshal(cfg)
	if err != nil {
		return "", fmt.Errorf("failed to encode sub-agent config: %w", err)
	}
	if _, err := configFile.Write(encodedConfig); err != nil {
		return "", fmt.Errorf("failed to write sub-agent config: %w", err)
	}

	executablePath, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("failed to locate mcphost executable: %w", err)
	}

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, executablePath, "--config", configPath, "--quiet", "--prompt", prompt)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.Env = os.Environ()

	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = strings.TrimSpace(stdout.String())
		}
		if detail == "" {
			detail = err.Error()
		}
		return "", fmt.Errorf("%s", detail)
	}

	return strings.TrimSpace(stdout.String()), nil
}

const subAgentDescription = `Runs an isolated nested MCPHost agent with a fresh prompt context.

- Use this to delegate bounded work to a sub-agent without polluting the parent agent's context window
- The sub-agent starts from a fresh conversation and can optionally load a markdown preprompt file
- By default the tool only returns "success" or "failure"
- Set include_response=true or provide output_instructions when the parent agent explicitly needs the sub-agent's final output

Common uses:
- Execute a self-contained research or implementation task in a limited prompt context
- Give the sub-agent its own markdown preprompt file via the server's prompt_file option
- Add per-call context or output-format requirements without changing the shared preprompt`
