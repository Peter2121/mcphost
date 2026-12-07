package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/viper"
	"gopkg.in/yaml.v3"
)

// MCPServerConfig represents configuration for an MCP server, supporting both
// local (stdio), remote (StreamableHTTP/SSE), and builtin (in-process) server types.
// It maintains backward compatibility with legacy configuration formats.
type MCPServerConfig struct {
	Type          string            `json:"type" yaml:"type" mapstructure:"type"`
	Command       []string          `json:"command,omitempty" yaml:"command,omitempty" mapstructure:"command"`
	Environment   map[string]string `json:"environment,omitempty" yaml:"environment,omitempty" mapstructure:"environment"`
	URL           string            `json:"url,omitempty" yaml:"url,omitempty" mapstructure:"url"`
	Name          string            `json:"name,omitempty" yaml:"name,omitempty" mapstructure:"name"`          // For builtin servers
	Options       map[string]any    `json:"options,omitempty" yaml:"options,omitempty" mapstructure:"options"` // For builtin servers
	AllowedTools  []string          `json:"allowedTools,omitempty" yaml:"allowedTools,omitempty" mapstructure:"allowedTools"`
	ExcludedTools []string          `json:"excludedTools,omitempty" yaml:"excludedTools,omitempty" mapstructure:"excludedTools"`

	// Legacy fields for backward compatibility
	Transport string         `json:"transport,omitempty" yaml:"transport,omitempty" mapstructure:"transport"`
	Args      []string       `json:"args,omitempty" yaml:"args,omitempty" mapstructure:"args"`
	Env       map[string]any `json:"env,omitempty" yaml:"env,omitempty" mapstructure:"env"`
	Headers   []string       `json:"headers,omitempty" yaml:"headers,omitempty" mapstructure:"headers"`
}

// UnmarshalJSON handles both new and legacy config formats for backward compatibility.
// New format uses "type" field with "local", "remote", or "builtin" values.
// Legacy format uses "transport", "command", "args", and "env" fields.
func (s *MCPServerConfig) UnmarshalJSON(data []byte) error {
	// First try to unmarshal as the new format
	type newFormat struct {
		Type          string            `json:"type"`
		Command       []string          `json:"command,omitempty"`
		Environment   map[string]string `json:"environment,omitempty"`
		URL           string            `json:"url,omitempty"`
		Headers       []string          `json:"headers,omitempty"`
		Name          string            `json:"name,omitempty"`
		Options       map[string]any    `json:"options,omitempty"`
		AllowedTools  []string          `json:"allowedTools,omitempty" yaml:"allowedTools,omitempty"`
		ExcludedTools []string          `json:"excludedTools,omitempty" yaml:"excludedTools,omitempty"`
	}

	// Also try legacy format
	type legacyFormat struct {
		Transport string `json:"transport,omitempty"`
		// Command is a string in hand-written legacy configs, but becomes a
		// []string once the config has been loaded and re-marshalled (e.g. the
		// sub-agent config clone), so both shapes must be accepted.
		Command       json.RawMessage `json:"command,omitempty"`
		Args          []string        `json:"args,omitempty"`
		Env           map[string]any  `json:"env,omitempty"`
		URL           string          `json:"url,omitempty"`
		Headers       []string        `json:"headers,omitempty"`
		AllowedTools  []string        `json:"allowedTools,omitempty" yaml:"allowedTools,omitempty"`
		ExcludedTools []string        `json:"excludedTools,omitempty" yaml:"excludedTools,omitempty"`
	}

	// Try new format first
	var newConfig newFormat
	if err := json.Unmarshal(data, &newConfig); err == nil && newConfig.Type != "" {
		s.Type = newConfig.Type
		s.Command = newConfig.Command
		s.Environment = newConfig.Environment
		s.URL = newConfig.URL
		s.Headers = newConfig.Headers
		s.Name = newConfig.Name
		s.Options = newConfig.Options
		s.AllowedTools = newConfig.AllowedTools
		s.ExcludedTools = newConfig.ExcludedTools
		return nil
	}

	// Fall back to legacy format
	var legacyConfig legacyFormat
	if err := json.Unmarshal(data, &legacyConfig); err != nil {
		return err
	}

	legacyCommand, err := parseLegacyCommand(legacyConfig.Command)
	if err != nil {
		return err
	}

	// Convert legacy format to new format
	s.Transport = legacyConfig.Transport
	switch {
	case len(legacyCommand) == 1:
		// Executable only: arguments come from "args" (same rule as the
		// connection pool, which uses Args when Command has no arguments).
		s.Command = append(legacyCommand, legacyConfig.Args...)
	case len(legacyCommand) > 1:
		// Command already carries its arguments; keep it unchanged.
		s.Command = legacyCommand
	}
	s.Args = legacyConfig.Args
	s.Env = legacyConfig.Env
	s.URL = legacyConfig.URL
	s.Headers = legacyConfig.Headers
	s.AllowedTools = legacyConfig.AllowedTools
	s.ExcludedTools = legacyConfig.ExcludedTools

	// Infer type from legacy format for better compatibility
	// Only set Type when it doesn't change existing transport behavior
	if len(s.Command) > 0 {
		s.Type = "local" // This maps to "stdio" which matches legacy behavior
	}
	// Don't set Type for URL-only configs to preserve legacy "sse" behavior
	// The URL will be handled by the legacy fallback logic in GetTransportType()

	return nil
}

// parseLegacyCommand decodes a legacy "command" value given either as a string
// or as an array of strings. Empty values yield a nil slice.
func parseLegacyCommand(raw json.RawMessage) ([]string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}

	var single string
	if err := json.Unmarshal(raw, &single); err == nil {
		if single == "" {
			return nil, nil
		}
		return []string{single}, nil
	}

	var list []string
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("invalid \"command\": must be a string or an array of strings: %w", err)
	}
	if len(list) == 0 {
		return nil, nil
	}
	return list, nil
}

// AdaptiveColor represents a color that adapts to light and dark themes.
// Either light or dark can be specified, or both for theme-aware coloring.
type AdaptiveColor struct {
	Light string `json:"light,omitempty" yaml:"light,omitempty" mapstructure:"light"`
	Dark  string `json:"dark,omitempty" yaml:"dark,omitempty" mapstructure:"dark"`
}

// Theme defines the color scheme for the application UI with adaptive colors
// that support both light and dark modes.
type Theme struct {
	Primary     AdaptiveColor `json:"primary" yaml:"primary" mapstructure:"primary"`
	Secondary   AdaptiveColor `json:"secondary" yaml:"secondary" mapstructure:"secondary"`
	Success     AdaptiveColor `json:"success" yaml:"success" mapstructure:"success"`
	Warning     AdaptiveColor `json:"warning" yaml:"warning" mapstructure:"warning"`
	Error       AdaptiveColor `json:"error" yaml:"error" mapstructure:"error"`
	Info        AdaptiveColor `json:"info" yaml:"info" mapstructure:"info"`
	Text        AdaptiveColor `json:"text" yaml:"text" mapstructure:"text"`
	Muted       AdaptiveColor `json:"muted" yaml:"muted" mapstructure:"muted"`
	VeryMuted   AdaptiveColor `json:"very-muted" yaml:"very-muted" mapstructure:"very-muted"`
	Background  AdaptiveColor `json:"background" yaml:"background" mapstructure:"background"`
	Border      AdaptiveColor `json:"border" yaml:"border" mapstructure:"border"`
	MutedBorder AdaptiveColor `json:"muted-border" yaml:"muted-border" mapstructure:"muted-border"`
	System      AdaptiveColor `json:"system" yaml:"system" mapstructure:"system"`
	Tool        AdaptiveColor `json:"tool" yaml:"tool" mapstructure:"tool"`
	Accent      AdaptiveColor `json:"accent" yaml:"accent" mapstructure:"accent"`
	Highlight   AdaptiveColor `json:"highlight" yaml:"highlight" mapstructure:"highlight"`
}

// MarkdownTheme defines the color scheme for markdown rendering with syntax
// highlighting support and adaptive colors for light and dark modes.
type MarkdownTheme struct {
	Text    AdaptiveColor `json:"text" yaml:"text" mapstructure:"text"`
	Muted   AdaptiveColor `json:"muted" yaml:"muted" mapstructure:"muted"`
	Heading AdaptiveColor `json:"heading" yaml:"heading" mapstructure:"heading"`
	Emph    AdaptiveColor `json:"emph" yaml:"emph" mapstructure:"emph"`
	Strong  AdaptiveColor `json:"strong" yaml:"strong" mapstructure:"strong"`
	Link    AdaptiveColor `json:"link" yaml:"link" mapstructure:"link"`
	Code    AdaptiveColor `json:"code" yaml:"code" mapstructure:"code"`
	Error   AdaptiveColor `json:"error" yaml:"error" mapstructure:"error"`
	Keyword AdaptiveColor `json:"keyword" yaml:"keyword" mapstructure:"keyword"`
	String  AdaptiveColor `json:"string" yaml:"string" mapstructure:"string"`
	Number  AdaptiveColor `json:"number" yaml:"number" mapstructure:"number"`
	Comment AdaptiveColor `json:"comment" yaml:"comment" mapstructure:"comment"`
}

// SkillsConfig controls discovery and filtering of agent skills.
type SkillsConfig struct {
	Enabled        *bool    `json:"enabled,omitempty" yaml:"enabled,omitempty" mapstructure:"enabled"`
	AllowedSkills  []string `json:"allowedSkills,omitempty" yaml:"allowedSkills,omitempty" mapstructure:"allowedSkills"`
	ExcludedSkills []string `json:"excludedSkills,omitempty" yaml:"excludedSkills,omitempty" mapstructure:"excludedSkills"`
	Locations      []string `json:"locations,omitempty" yaml:"locations,omitempty" mapstructure:"locations"`
}

// EnabledValue reports whether skill discovery is enabled. Skills default to enabled.
func (s SkillsConfig) EnabledValue() bool {
	return s.Enabled == nil || *s.Enabled
}

// IsConfigured reports whether any skill-specific configuration has been provided.
func (s SkillsConfig) IsConfigured() bool {
	return s.Enabled != nil || len(s.AllowedSkills) > 0 || len(s.ExcludedSkills) > 0 || len(s.Locations) > 0
}

// Config represents the complete application configuration including MCP servers,
// model settings, UI preferences, and API credentials. It supports both command-line
// flags and configuration file settings.
type Config struct {
	MCPServers     map[string]MCPServerConfig `json:"mcpServers" yaml:"mcpServers" mapstructure:"mcpServers"`
	Skills         SkillsConfig               `json:"skills,omitempty" yaml:"skills,omitempty" mapstructure:"skills"`
	Model          string                     `json:"model,omitempty" yaml:"model,omitempty" mapstructure:"model"`
	MaxSteps       int                        `json:"max-steps,omitempty" yaml:"max-steps,omitempty" mapstructure:"max-steps"`
	Debug          bool                       `json:"debug,omitempty" yaml:"debug,omitempty" mapstructure:"debug"`
	Compact        bool                       `json:"compact,omitempty" yaml:"compact,omitempty" mapstructure:"compact"`
	SystemPrompt   string                     `json:"system-prompt,omitempty" yaml:"system-prompt,omitempty" mapstructure:"system-prompt"`
	ProviderAPIKey string                     `json:"provider-api-key,omitempty" yaml:"provider-api-key,omitempty" mapstructure:"provider-api-key"`
	ProviderURL    string                     `json:"provider-url,omitempty" yaml:"provider-url,omitempty" mapstructure:"provider-url"`
	Prompt         string                     `json:"prompt,omitempty" yaml:"prompt,omitempty" mapstructure:"prompt"`
	NoExit         bool                       `json:"no-exit,omitempty" yaml:"no-exit,omitempty" mapstructure:"no-exit"`
	Stream         *bool                      `json:"stream,omitempty" yaml:"stream,omitempty" mapstructure:"stream"`
	Theme          any                        `json:"theme" yaml:"theme" mapstructure:"theme"`
	MarkdownTheme  any                        `json:"markdown-theme" yaml:"markdown-theme" mapstructure:"markdown-theme"`
	// Model generation parameters
	MaxTokens     int      `json:"max-tokens,omitempty" yaml:"max-tokens,omitempty" mapstructure:"max-tokens"`
	Temperature   *float32 `json:"temperature,omitempty" yaml:"temperature,omitempty" mapstructure:"temperature"`
	TopP          *float32 `json:"top-p,omitempty" yaml:"top-p,omitempty" mapstructure:"top-p"`
	TopK          *int32   `json:"top-k,omitempty" yaml:"top-k,omitempty" mapstructure:"top-k"`
	StopSequences []string `json:"stop-sequences,omitempty" yaml:"stop-sequences,omitempty" mapstructure:"stop-sequences"`

	// TLS configuration
	TLSSkipVerify bool `json:"tls-skip-verify,omitempty" yaml:"tls-skip-verify,omitempty" mapstructure:"tls-skip-verify"`
}

// GetTransportType returns the transport type for the server config, mapping
// simplified type names to actual transport protocols. Supports legacy format
// detection and automatic type inference from configuration.
func (s *MCPServerConfig) GetTransportType() string {
	// Legacy format support - check explicit transport first
	if s.Transport != "" {
		return s.Transport
	}

	// New simplified format
	if s.Type != "" {
		switch s.Type {
		case "local":
			return "stdio"
		case "remote":
			return "streamable"
		case "builtin":
			return "inprocess"
		default:
			return s.Type
		}
	}

	// Backward compatibility: infer transport type
	if len(s.Command) > 0 {
		return "stdio"
	}
	if s.URL != "" {
		return "sse"
	}
	return "stdio" // default
}

// Validate validates the configuration, ensuring required fields are present
// for each server type and that tool filters are used correctly. Returns an
// error describing any validation failures.
func (c *Config) Validate() error {
	if len(c.Skills.AllowedSkills) > 0 && len(c.Skills.ExcludedSkills) > 0 {
		return fmt.Errorf("skills: allowedSkills and excludedSkills are mutually exclusive")
	}

	for serverName, serverConfig := range c.MCPServers {
		if len(serverConfig.AllowedTools) > 0 && len(serverConfig.ExcludedTools) > 0 {
			return fmt.Errorf("server %s: allowedTools and excludedTools are mutually exclusive", serverName)
		}

		transport := serverConfig.GetTransportType()
		switch transport {
		case "stdio":
			// Check both new and legacy command formats
			if len(serverConfig.Command) == 0 && serverConfig.Transport == "" {
				return fmt.Errorf("server %s: command is required for stdio transport", serverName)
			}
		case "sse", "streamable":
			if serverConfig.URL == "" {
				return fmt.Errorf("server %s: url is required for %s transport", serverName, transport)
			}
		case "inprocess":
			if serverConfig.Name == "" {
				return fmt.Errorf("server %s: name is required for builtin servers", serverName)
			}
		default:
			return fmt.Errorf("server %s: unsupported transport type '%s'. Supported types: stdio, sse, streamable, inprocess", serverName, transport)
		}
	}
	return nil
}

// LoadSystemPrompt loads system prompt from file or returns the string directly.
// If input is a path to an existing file, its contents are read and returned.
// Otherwise, the input string is returned as-is.
func LoadSystemPrompt(input string) (string, error) {
	if input == "" {
		return "", nil
	}

	// Check if input is a file that exists
	if _, err := os.Stat(input); err == nil {
		// Read the entire file as plain text
		content, err := os.ReadFile(input)
		if err != nil {
			return "", fmt.Errorf("error reading system prompt file: %v", err)
		}
		return strings.TrimSpace(string(content)), nil
	}

	// Treat as direct string
	return input, nil
}

// EnsureConfigExists checks if a config file exists and creates a default one if not.
// It searches for .mcphost.{yml,yaml,json} or legacy .mcp.{yml,yaml,json} files in
// the user's home directory. If none exist, creates a default .mcphost.yml with examples.
func EnsureConfigExists() error {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("error getting home directory: %v", err)
	}

	// Check for existing config files (new format first, then legacy)
	configNames := []string{".mcphost", ".mcp"}
	configTypes := []string{"yml", "yaml", "json"}

	for _, configName := range configNames {
		for _, configType := range configTypes {
			configPath := filepath.Join(homeDir, configName+"."+configType)
			if _, err := os.Stat(configPath); err == nil {
				// Config file exists, no need to create
				return nil
			}
		}
	}

	// No config file found, create default
	return createDefaultConfig(homeDir)
}

// createDefaultConfig creates a default .mcphost.yml file in the user's home directory
func createDefaultConfig(homeDir string) error {
	configPath := filepath.Join(homeDir, ".mcphost.yml")

	// Create the file
	file, err := os.Create(configPath)
	if err != nil {
		return fmt.Errorf("error creating config file: %v", err)
	}
	defer func() { _ = file.Close() }()

	// Write a comprehensive YAML template with examples
	content := `# MCPHost Configuration File
# All command-line flags can be configured here
# This demonstrates the simplified local/remote/builtin server configuration

# MCP Servers configuration
# Add your MCP servers here
# Examples for different server types:
# mcpServers:
#   # Local MCP servers - run commands locally via stdio transport
#   filesystem-local:
#     type: "local"
#     command: ["npx", "@modelcontextprotocol/server-filesystem", "/tmp"]
#     environment:
#       DEBUG: "true"
#       LOG_LEVEL: "info"
#   
#   sqlite:
#     type: "local" 
#     command: ["uvx", "mcp-server-sqlite", "--db-path", "/tmp/example.db"]
#     environment:
#       SQLITE_DEBUG: "1"
#   
#   # Builtin MCP servers - run in-process for optimal performance
#   filesystem-builtin:
#     type: "builtin"
#     name: "fs"
#     options:
#       allowed_directories: ["/tmp", "/home/user/documents"]
#     allowedTools: ["read_file", "write_file", "list_directory"]
#   
#   # Minimal builtin server - defaults to current working directory
#   filesystem-cwd:
#     type: "builtin"
#     name: "fs"
#   
#   # Bash server for shell commands
#   bash:
#     type: "builtin"
#     name: "bash"
#   
#   # Todo server for task management
#   todo:
#     type: "builtin"
#     name: "todo"
#   
#   # Fetch server for web content
#   fetch:
#     type: "builtin"
#     name: "fetch"
#   
#   # Sub-agent server for isolated nested MCPHost runs
#   subagent:
#     type: "builtin"
#     name: "subagent"
#     options:
#       prompt_path: "./prompts/subagents"
#       max_steps: 8
#   
#   # Remote MCP servers - connect via StreamableHTTP transport
#   # Optional 'headers' field can be used for authentication and custom headers
#   websearch:
#     type: "remote"
#     url: "https://api.example.com/mcp"
#   
#   weather:
#     type: "remote"
#     url: "https://weather-mcp.example.com"
#   
#   # Legacy format still supported for backward compatibility:
#   # legacy-server:
#   #   command: npx
#   #   args: ["@modelcontextprotocol/server-filesystem", "/path"]
#   #   env:
#   #     MY_VAR: "value"

# Agent Skills configuration (all optional)
# Skills are discovered from:
#   - Project: .github/skills, .claude/skills, .agents/skills
#   - Personal: ~/.copilot/skills, ~/.claude/skills, ~/.agents/skills
# skills:
#   enabled: true
#   allowedSkills: ["btca-cli"]
#   # excludedSkills: ["legacy-workflow"]
#   # locations: ["./custom-skills"]

mcpServers:

# Application settings (all optional)
# model: "anthropic/claude-sonnet-4-5-20250929"  # Default model to use
# max-steps: 10                                # Maximum agent steps (0 for unlimited)
# debug: false                                 # Enable debug logging
# system-prompt: "/path/to/system-prompt.txt" # System prompt text file

# Model generation parameters (all optional)
# max-tokens: 4096                             # Maximum tokens in response
# temperature: 0.7                             # Randomness (0.0-1.0)
# top-p: 0.95                                  # Nucleus sampling (0.0-1.0)
# top-k: 40                                    # Top K sampling
# stop-sequences: ["Human:", "Assistant:"]     # Custom stop sequences

# API Configuration (can also use environment variables)
# provider-api-key: "your-api-key"         # API key for OpenAI, Anthropic, or Google
# provider-url: "https://api.openai.com/v1" # Base URL for OpenAI, Anthropic, or Ollama
`

	_, err = file.WriteString(content)
	if err != nil {
		return fmt.Errorf("error writing config content: %v", err)
	}

	return nil
}

// FilepathOr reads a configuration value that can be either a direct value or a
// filepath to a JSON/YAML file containing the value. If the value is a string
// starting with "~/" or a relative path, it's expanded to an absolute path.
// The contents of the file are then unmarshaled into the provided value pointer.
func FilepathOr[T any](key string, value *T) error {
	var field any
	err := viper.UnmarshalKey(key, &field)
	if err != nil {
		return err
	}
	switch f := field.(type) {
	case string:
		{
			absPath := f
			if strings.HasPrefix(absPath, "~/") {
				home, err := os.UserHomeDir()
				if err != nil {
					return err
				}
				filepath.Join(home, absPath[2:])
			}
			if !filepath.IsAbs(absPath) {
				// base := GetConfigPath()
				base := configPath
				if base == "" {
					fmt.Fprintf(os.Stderr, "unable to build relative path to config.")
					os.Exit(1)
				}
				absPath = filepath.Join(filepath.Dir(base), absPath)
			}
			b, err := os.ReadFile(absPath)
			if err != nil {
				fmt.Fprintf(os.Stderr, "%q", err)
				os.Exit(1)
			}
			if filepath.Ext(absPath) == ".json" {
				return json.Unmarshal(b, value)
			}

			if filepath.Ext(absPath) == ".yaml" {
				return yaml.Unmarshal(b, value)
			}
		}
	case map[string]any:
		return viper.UnmarshalKey(key, value)
	default:
		return fmt.Errorf("invalid type for field %q", key)
	}
	return nil
}

var configPath string

// SetConfigPath sets the configuration file path for resolving relative paths
// in configuration values. This should be called when the configuration file
// location is known.
func SetConfigPath(path string) {
	configPath = path
}
