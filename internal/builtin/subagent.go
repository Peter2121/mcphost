package builtin

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"charm.land/fantasy"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"github.com/mark3labs/mcphost/internal/config"
	"github.com/mark3labs/mcphost/internal/subagentstats"
)

const defaultSubAgentMaxSteps = 10

type subAgentConfig struct {
	PromptFile   string
	PromptPath   string
	SystemPrompt string
	MaxSteps     int
}

type subAgentServer struct {
	modelString string
	hostConfig  *config.Config
	defaults    subAgentConfig
	runner      subAgentRunner
	logf        subAgentLogFunc
}

type subAgentRunner func(ctx context.Context, cfg *config.Config, prompt string) (stdout string, stats *subagentstats.Payload, err error)
type subAgentLogFunc func(format string, args ...any)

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
		logf:        defaultSubAgentLogf,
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
			mcp.Description("Optional prompt file path used as the sub-agent preprompt. When prompt_path is set to a directory, relative values are resolved against it"),
		),
		mcp.WithString("prompt_path",
			mcp.Description("Optional prompt path used as the sub-agent preprompt source. Accepts a file or directory and overrides the server default for this call"),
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
	promptPath := strings.TrimSpace(request.GetString("prompt_path", s.defaults.PromptPath))
	systemPromptAppend := strings.TrimSpace(request.GetString("system_prompt_append", ""))
	outputInstructions := strings.TrimSpace(request.GetString("output_instructions", ""))
	includeResponse := request.GetBool("include_response", false) || outputInstructions != ""

	systemPrompt, promptOverrides, err := s.buildSystemPrompt(promptPath, promptFile, systemPromptAppend)
	if err != nil {
		return s.failureResult(err, includeResponse), nil
	}

	maxSteps := s.defaults.effectiveMaxSteps()
	if promptOverrides != nil && promptOverrides.MaxSteps > 0 {
		maxSteps = promptOverrides.MaxSteps
	}
	if override := int(request.GetFloat("max_steps", 0)); override > 0 {
		maxSteps = override
	}

	childConfig, err := s.buildChildConfig(systemPrompt, promptOverrides, maxSteps)
	if err != nil {
		return s.failureResult(err, includeResponse), nil
	}

	s.logTask("starting", task, nil)
	responseText, subStats, err := s.runner(ctx, childConfig, buildSubAgentPrompt(task, contextText, outputInstructions))
	if err != nil {
		s.logTask("failed", task, err)
		return s.failureResult(fmt.Errorf("sub-agent execution failed: %w", err), includeResponse), nil
	}
	s.logTask("completed", task, nil)

	if includeResponse {
		return withSubAgentMeta(mcp.NewToolResultText(responseText), "success", responseText, subStats), nil
	}

	return withSubAgentMeta(mcp.NewToolResultText("success"), "success", responseText, subStats), nil
}

func (s *subAgentServer) buildSystemPrompt(promptPath string, promptFile string, systemPromptAppend string) (string, *config.Config, error) {
	var sections []string

	if s.defaults.SystemPrompt != "" {
		sections = append(sections, strings.TrimSpace(s.defaults.SystemPrompt))
	}

	promptOverrides := &config.Config{}
	promptSource := resolvePromptSource(promptPath, promptFile)
	if promptSource != "" {
		promptDefinition, err := loadPromptDefinition(promptSource)
		if err != nil {
			return "", nil, err
		}
		sections = append(sections, promptDefinition.Sections...)
		promptOverrides = promptDefinition.Config
	}

	if systemPromptAppend != "" {
		sections = append(sections, systemPromptAppend)
	}

	return joinPromptSections(sections...), promptOverrides, nil
}

func (s *subAgentServer) buildChildConfig(systemPrompt string, promptOverrides *config.Config, maxSteps int) (*config.Config, error) {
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

	applySubAgentConfigOverrides(&childConfig, promptOverrides)
	removeNestedSubAgentServers(&childConfig)

	childConfig.SystemPrompt = systemPrompt
	childConfig.Prompt = ""
	childConfig.MaxSteps = maxSteps
	if promptOverrides != nil && strings.TrimSpace(promptOverrides.Model) != "" {
		childConfig.Model = strings.TrimSpace(promptOverrides.Model)
	} else {
		childConfig.Model = s.modelString
	}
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

	return withSubAgentMeta(mcp.NewToolResultError(message), "failure", err.Error(), nil)
}

func withSubAgentMeta(result *mcp.CallToolResult, status string, detail string, usage *subagentstats.Payload) *mcp.CallToolResult {
	fields := map[string]any{
		"status": status,
		"detail": detail,
	}
	if usage != nil {
		fields["subagent_usage"] = usage
	}
	result.Meta = &mcp.Meta{
		AdditionalFields: fields,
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

	if promptPath, ok := options["prompt_path"]; ok {
		value, ok := promptPath.(string)
		if !ok {
			return subAgentConfig{}, fmt.Errorf("prompt_path must be a string")
		}
		cfg.PromptPath = strings.TrimSpace(value)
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

func resolvePromptSource(promptPath string, promptFile string) string {
	if promptFile != "" {
		if promptPath != "" && !filepath.IsAbs(promptFile) {
			return filepath.Join(promptPath, promptFile)
		}
		return promptFile
	}

	return promptPath
}

type subAgentPromptDefinition struct {
	Sections []string
	Config   *config.Config
}

func loadPromptDefinition(promptSource string) (*subAgentPromptDefinition, error) {
	info, err := os.Stat(promptSource)
	if err != nil {
		return nil, fmt.Errorf("failed to read prompt source %q: %w", promptSource, err)
	}

	if !info.IsDir() {
		return loadPromptFileDefinition(promptSource)
	}

	promptFiles, err := listPromptFiles(promptSource)
	if err != nil {
		return nil, err
	}
	if len(promptFiles) == 0 {
		return nil, fmt.Errorf("prompt_path %q does not contain any prompt files", promptSource)
	}

	definition := &subAgentPromptDefinition{
		Sections: make([]string, 0, len(promptFiles)),
		Config:   &config.Config{},
	}
	for _, promptFile := range promptFiles {
		relativePath, err := filepath.Rel(promptSource, promptFile)
		if err != nil {
			return nil, fmt.Errorf("failed to resolve prompt file %q relative to %q: %w", promptFile, promptSource, err)
		}

		fileDefinition, err := loadPromptFileDefinition(promptFile)
		if err != nil {
			return nil, fmt.Errorf("failed to load prompt file %q from prompt_path %q: %w", promptFile, promptSource, err)
		}

		mergeSubAgentPromptConfig(definition.Config, fileDefinition.Config)

		combinedText := joinPromptSections(fileDefinition.Sections...)
		if combinedText == "" {
			continue
		}

		definition.Sections = append(definition.Sections, fmt.Sprintf("Prompt file: %s\n\n%s", filepath.ToSlash(relativePath), combinedText))
	}

	if len(definition.Sections) == 0 && !hasSubAgentPromptOverrides(definition.Config) {
		return nil, fmt.Errorf("prompt_path %q does not contain any non-empty prompt files", promptSource)
	}

	return definition, nil
}

func loadPromptFileDefinition(promptFile string) (*subAgentPromptDefinition, error) {
	content, err := os.ReadFile(promptFile)
	if err != nil {
		return nil, fmt.Errorf("failed to read prompt_file %q: %w", promptFile, err)
	}

	promptConfig, err := config.ParsePromptContent(string(content))
	if err != nil {
		return nil, fmt.Errorf("failed to parse prompt_file %q: %w", promptFile, err)
	}

	return &subAgentPromptDefinition{
		Sections: buildSubAgentPromptSections(promptConfig),
		Config:   sanitizeSubAgentPromptConfig(promptConfig),
	}, nil
}

func listPromptFiles(promptDir string) ([]string, error) {
	var promptFiles []string

	err := filepath.WalkDir(promptDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if d.IsDir() {
			if path != promptDir && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}

		if strings.HasPrefix(d.Name(), ".") || !isPromptFile(path) {
			return nil
		}

		promptFiles = append(promptFiles, path)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to walk prompt_path %q: %w", promptDir, err)
	}

	sort.Strings(promptFiles)
	return promptFiles, nil
}

func isPromptFile(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".md", ".markdown", ".txt":
		return true
	default:
		return false
	}
}

func buildSubAgentPromptSections(promptConfig *config.Config) []string {
	if promptConfig == nil {
		return nil
	}
	return compactPromptSections(promptConfig.SystemPrompt, promptConfig.Prompt)
}

func compactPromptSections(parts ...string) []string {
	filtered := make([]string, 0, len(parts))
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed != "" {
			filtered = append(filtered, trimmed)
		}
	}
	return filtered
}

func sanitizeSubAgentPromptConfig(promptConfig *config.Config) *config.Config {
	if promptConfig == nil {
		return &config.Config{}
	}

	sanitized := *promptConfig
	sanitized.SystemPrompt = ""
	sanitized.Prompt = ""

	return &sanitized
}

func hasSubAgentPromptOverrides(promptConfig *config.Config) bool {
	if promptConfig == nil {
		return false
	}

	return len(promptConfig.MCPServers) > 0 ||
		promptConfig.Skills.IsConfigured() ||
		promptConfig.Model != "" ||
		promptConfig.MaxSteps > 0 ||
		promptConfig.ProviderAPIKey != "" ||
		promptConfig.ProviderURL != "" ||
		promptConfig.MaxTokens > 0 ||
		promptConfig.Temperature != nil ||
		promptConfig.TopP != nil ||
		promptConfig.TopK != nil ||
		len(promptConfig.StopSequences) > 0 ||
		promptConfig.Stream != nil ||
		promptConfig.NoExit ||
		promptConfig.TLSSkipVerify
}

func mergeSubAgentPromptConfig(base *config.Config, override *config.Config) {
	if base == nil || override == nil {
		return
	}

	if len(override.MCPServers) > 0 {
		base.MCPServers = override.MCPServers
	}
	if override.Skills.IsConfigured() {
		base.Skills = override.Skills
	}
	if override.Model != "" {
		base.Model = override.Model
	}
	if override.MaxSteps > 0 {
		base.MaxSteps = override.MaxSteps
	}
	if override.ProviderAPIKey != "" {
		base.ProviderAPIKey = override.ProviderAPIKey
	}
	if override.ProviderURL != "" {
		base.ProviderURL = override.ProviderURL
	}
	if override.MaxTokens > 0 {
		base.MaxTokens = override.MaxTokens
	}
	if override.Temperature != nil {
		temperature := *override.Temperature
		base.Temperature = &temperature
	}
	if override.TopP != nil {
		topP := *override.TopP
		base.TopP = &topP
	}
	if override.TopK != nil {
		topK := *override.TopK
		base.TopK = &topK
	}
	if len(override.StopSequences) > 0 {
		base.StopSequences = append([]string(nil), override.StopSequences...)
	}
	if override.Stream != nil {
		stream := *override.Stream
		base.Stream = &stream
	}
	if override.NoExit {
		base.NoExit = true
	}
	if override.TLSSkipVerify {
		base.TLSSkipVerify = true
	}
}

func applySubAgentConfigOverrides(childConfig *config.Config, promptOverrides *config.Config) {
	if childConfig == nil || promptOverrides == nil {
		return
	}

	mergeSubAgentPromptConfig(childConfig, promptOverrides)
}

func removeNestedSubAgentServers(childConfig *config.Config) {
	if childConfig == nil {
		return
	}

	for serverName, serverConfig := range childConfig.MCPServers {
		if serverConfig.GetTransportType() == "inprocess" && serverConfig.Name == "subagent" {
			delete(childConfig.MCPServers, serverName)
		}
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

func defaultSubAgentLogf(format string, args ...any) {
	_, _ = fmt.Fprintf(os.Stderr, format+"\n", args...)
}

func (s *subAgentServer) logTask(status string, task string, err error) {
	if s == nil || s.logf == nil {
		return
	}

	summary := summarizeSubAgentTask(task)
	if err != nil {
		s.logf("[subagent] %s: %s (%v)", status, summary, err)
		return
	}

	s.logf("[subagent] %s: %s", status, summary)
}

func summarizeSubAgentTask(task string) string {
	const maxLen = 120

	collapsed := strings.Join(strings.Fields(task), " ")
	if collapsed == "" {
		return "<empty task>"
	}
	if len(collapsed) <= maxLen {
		return collapsed
	}
	return collapsed[:maxLen-3] + "..."
}

func runSubAgentProcess(ctx context.Context, cfg *config.Config, prompt string) (string, *subagentstats.Payload, error) {
	configFile, err := os.CreateTemp("", "mcphost-subagent-*.json")
	if err != nil {
		return "", nil, fmt.Errorf("failed to create temporary config: %w", err)
	}
	configPath := configFile.Name()
	defer func() {
		_ = configFile.Close()
		_ = os.Remove(configPath)
	}()

	encodedConfig, err := json.Marshal(cfg)
	if err != nil {
		return "", nil, fmt.Errorf("failed to encode sub-agent config: %w", err)
	}
	if _, err := configFile.Write(encodedConfig); err != nil {
		return "", nil, fmt.Errorf("failed to write sub-agent config: %w", err)
	}

	executablePath, err := os.Executable()
	if err != nil {
		return "", nil, fmt.Errorf("failed to locate mcphost executable: %w", err)
	}

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, executablePath, "--config", configPath, "--quiet", "--prompt", prompt)
	// Keep nested prompt-mode runs isolated from the parent terminal session.
	cmd.Stdin = bytes.NewReader(nil)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.Env = append(os.Environ(), subagentstats.EmitEnv+"=1")

	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = strings.TrimSpace(stdout.String())
		}
		if detail == "" {
			detail = err.Error()
		}
		return "", nil, fmt.Errorf("%s", detail)
	}

	stats := subagentstats.ParseFromStderr(stderr.String())
	return strings.TrimSpace(stdout.String()), stats, nil
}

const subAgentDescription = `Runs an isolated nested MCPHost agent with a fresh prompt context.

- Use this to delegate bounded work to a sub-agent without polluting the parent agent's context window
- The sub-agent starts from a fresh conversation and can optionally load a prompt file or prompt directory
- By default the tool only returns "success" or "failure"
- Set include_response=true or provide output_instructions when the parent agent explicitly needs the sub-agent's final output

Common uses:
- Execute a self-contained research or implementation task in a limited prompt context
- Give the sub-agent its own prompt file via prompt_file, or a prompt library directory via prompt_path
- Add per-call context or output-format requirements without changing the shared preprompt`
