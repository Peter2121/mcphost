package skills

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"charm.land/fantasy"
	"github.com/mark3labs/mcphost/internal/config"
	"gopkg.in/yaml.v3"
)

const (
	loadSkillToolName  = "load_skill"
	maxResourceBytes   = 64 * 1024
	projectSkillScope  = "project"
	personalSkillScope = "personal"
)

var markdownLinkPattern = regexp.MustCompile(`\[[^\]]+\]\(([^)]+)\)`)

type frontmatter struct {
	Name                   string `yaml:"name"`
	Description            string `yaml:"description"`
	ArgumentHint           string `yaml:"argument-hint"`
	UserInvocable          *bool  `yaml:"user-invocable"`
	DisableModelInvocation bool   `yaml:"disable-model-invocation"`
	AllowedTools           any    `yaml:"allowed-tools"`
	License                string `yaml:"license"`
}

// Summary contains skill discovery metadata that can be safely injected into prompts.
type Summary struct {
	Name                   string
	Description            string
	Scope                  string
	ArgumentHint           string
	UserInvocable          bool
	DisableModelInvocation bool
}

type Skill struct {
	Summary
	Directory            string
	InstructionsMarkdown string
	License              string
	AllowedTools         []string
	Files                []string
	ReferencedPaths      []string
}

// Manager discovers skills, renders the discovery prompt, and exposes the loader tool.
type Manager struct {
	skills map[string]Skill
	order  []string
}

// NewManager discovers skills using the provided configuration.
func NewManager(cfg config.SkillsConfig) (*Manager, error) {
	manager := &Manager{
		skills: make(map[string]Skill),
	}

	if !cfg.EnabledValue() {
		return manager, nil
	}

	discovered, err := discover(cfg)
	if err != nil {
		return nil, err
	}

	for _, skill := range discovered {
		manager.skills[skill.Name] = skill
		manager.order = append(manager.order, skill.Name)
	}

	return manager, nil
}

// SkillNames returns discovered skill names in stable order.
func (m *Manager) SkillNames() []string {
	return append([]string(nil), m.order...)
}

// Tools returns the progressive skill loader tool when skills are available.
func (m *Manager) Tools() []fantasy.AgentTool {
	if len(m.order) == 0 {
		return nil
	}

	return []fantasy.AgentTool{
		&loadSkillTool{
			manager: m,
			toolInfo: fantasy.ToolInfo{
				Name:        loadSkillToolName,
				Description: "Load the full instructions and referenced resources for a discovered agent skill",
				Parameters: map[string]any{
					"skill": map[string]any{
						"type":        "string",
						"description": "The name of the discovered skill to load",
					},
				},
				Required: []string{"skill"},
			},
		},
	}
}

// PromptSection renders skill discovery metadata for the agent system prompt.
func (m *Manager) PromptSection() string {
	if len(m.order) == 0 {
		return ""
	}

	var sections []string
	sections = append(sections,
		"Agent skills are available and load progressively.",
		"1. Use the available skill metadata below to decide whether a skill is relevant.",
		fmt.Sprintf("2. Before following a skill's detailed workflow, call `%s` with the skill name to load its full instructions.", loadSkillToolName),
		"3. Skills marked manual_only should only be loaded when the user explicitly asks for that skill by name or clearly requests its exact capability.",
		"4. Do not assume details that are not present in the metadata; load the skill first when it is relevant.",
		"",
		"<available_skills>",
	)

	for _, name := range m.order {
		skill := m.skills[name]
		sections = append(sections,
			"<skill>",
			fmt.Sprintf("<name>%s</name>", skill.Name),
			fmt.Sprintf("<description>%s</description>", escapePromptText(skill.Description)),
			fmt.Sprintf("<scope>%s</scope>", skill.Scope),
			fmt.Sprintf("<manual_only>%t</manual_only>", skill.DisableModelInvocation),
			fmt.Sprintf("<user_invocable>%t</user_invocable>", skill.UserInvocable),
		)
		if skill.ArgumentHint != "" {
			sections = append(sections, fmt.Sprintf("<argument_hint>%s</argument_hint>", escapePromptText(skill.ArgumentHint)))
		}
		sections = append(sections, "</skill>")
	}

	sections = append(sections, "</available_skills>")
	return strings.Join(sections, "\n")
}

func (m *Manager) loadSkill(name string) (*loadedSkill, error) {
	skill, ok := m.skills[name]
	if !ok {
		return nil, fmt.Errorf("unknown skill %q", name)
	}

	resources := make([]loadedResource, 0, len(skill.ReferencedPaths))
	for _, relativePath := range skill.ReferencedPaths {
		resolvedPath, err := resolveSkillPath(skill.Directory, relativePath)
		if err != nil {
			return nil, fmt.Errorf("skill %s references invalid resource %q: %w", skill.Name, relativePath, err)
		}

		loaded, err := loadResource(skill.Directory, resolvedPath)
		if err != nil {
			return nil, fmt.Errorf("skill %s: %w", skill.Name, err)
		}
		resources = append(resources, loaded...)
	}

	return &loadedSkill{
		Name:                   skill.Name,
		Description:            skill.Description,
		Scope:                  skill.Scope,
		ArgumentHint:           skill.ArgumentHint,
		UserInvocable:          skill.UserInvocable,
		DisableModelInvocation: skill.DisableModelInvocation,
		License:                skill.License,
		AllowedTools:           append([]string(nil), skill.AllowedTools...),
		InstructionsMarkdown:   skill.InstructionsMarkdown,
		Files:                  append([]string(nil), skill.Files...),
		ReferencedResources:    resources,
	}, nil
}

type loadedSkill struct {
	Name                   string           `json:"name"`
	Description            string           `json:"description"`
	Scope                  string           `json:"scope"`
	ArgumentHint           string           `json:"argument_hint,omitempty"`
	UserInvocable          bool             `json:"user_invocable"`
	DisableModelInvocation bool             `json:"disable_model_invocation"`
	License                string           `json:"license,omitempty"`
	AllowedTools           []string         `json:"allowed_tools,omitempty"`
	InstructionsMarkdown   string           `json:"instructions_markdown"`
	Files                  []string         `json:"files,omitempty"`
	ReferencedResources    []loadedResource `json:"referenced_resources,omitempty"`
}

type loadedResource struct {
	Path       string `json:"path"`
	Content    string `json:"content,omitempty"`
	Omitted    bool   `json:"omitted,omitempty"`
	OmitReason string `json:"omit_reason,omitempty"`
}

type loadSkillTool struct {
	manager         *Manager
	toolInfo        fantasy.ToolInfo
	providerOptions fantasy.ProviderOptions
}

func (t *loadSkillTool) Info() fantasy.ToolInfo {
	return t.toolInfo
}

func (t *loadSkillTool) Run(_ context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
	var input struct {
		Skill string `json:"skill"`
	}
	if err := json.Unmarshal([]byte(call.Input), &input); err != nil {
		return fantasy.NewTextErrorResponse(fmt.Sprintf("invalid JSON arguments: %v", err)), nil
	}

	skillName := strings.TrimSpace(input.Skill)
	if skillName == "" {
		return fantasy.NewTextErrorResponse("skill parameter is required"), nil
	}

	loaded, err := t.manager.loadSkill(skillName)
	if err != nil {
		return fantasy.NewTextErrorResponse(err.Error()), nil
	}

	encoded, err := json.Marshal(loaded)
	if err != nil {
		return fantasy.ToolResponse{}, fmt.Errorf("failed to encode loaded skill %q: %w", skillName, err)
	}

	return fantasy.NewTextResponse(string(encoded)), nil
}

func (t *loadSkillTool) ProviderOptions() fantasy.ProviderOptions {
	return t.providerOptions
}

func (t *loadSkillTool) SetProviderOptions(opts fantasy.ProviderOptions) {
	t.providerOptions = opts
}

type skillRoot struct {
	Path  string
	Scope string
}

func discover(cfg config.SkillsConfig) ([]Skill, error) {
	roots, err := discoverRoots(cfg)
	if err != nil {
		return nil, err
	}

	allowed := make(map[string]struct{})
	if len(cfg.AllowedSkills) > 0 {
		for _, name := range cfg.AllowedSkills {
			allowed[strings.TrimSpace(name)] = struct{}{}
		}
	}

	excluded := make(map[string]struct{}, len(cfg.ExcludedSkills))
	for _, name := range cfg.ExcludedSkills {
		excluded[strings.TrimSpace(name)] = struct{}{}
	}

	skillsByName := make(map[string]Skill)
	var order []string

	for _, root := range roots {
		entries, err := os.ReadDir(root.Path)
		if err != nil {
			return nil, fmt.Errorf("failed to read skill location %q: %w", root.Path, err)
		}

		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, entry := range entries {
			if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
				continue
			}

			skill, err := loadSkill(root.Scope, filepath.Join(root.Path, entry.Name()))
			if err != nil {
				return nil, err
			}

			if len(allowed) > 0 {
				if _, ok := allowed[skill.Name]; !ok {
					continue
				}
			}
			if _, ok := excluded[skill.Name]; ok {
				continue
			}
			if _, exists := skillsByName[skill.Name]; exists {
				continue
			}

			skillsByName[skill.Name] = skill
			order = append(order, skill.Name)
		}
	}

	discovered := make([]Skill, 0, len(order))
	for _, name := range order {
		discovered = append(discovered, skillsByName[name])
	}

	return discovered, nil
}

func discoverRoots(cfg config.SkillsConfig) ([]skillRoot, error) {
	projectBase, err := detectProjectBase()
	if err != nil {
		return nil, err
	}

	projectRoots := []string{
		filepath.Join(projectBase, ".github", "skills"),
		filepath.Join(projectBase, ".claude", "skills"),
		filepath.Join(projectBase, ".agents", "skills"),
	}

	homeDir, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("failed to locate home directory: %w", err)
	}

	personalRoots := []string{
		filepath.Join(homeDir, ".copilot", "skills"),
		filepath.Join(homeDir, ".claude", "skills"),
		filepath.Join(homeDir, ".agents", "skills"),
	}

	var roots []skillRoot
	seen := make(map[string]struct{})
	addRoot := func(path string, scope string) {
		if path == "" {
			return
		}
		cleanPath := filepath.Clean(path)
		if _, err := os.Stat(cleanPath); err != nil {
			return
		}
		if _, exists := seen[cleanPath]; exists {
			return
		}
		seen[cleanPath] = struct{}{}
		roots = append(roots, skillRoot{Path: cleanPath, Scope: scope})
	}

	for _, root := range projectRoots {
		addRoot(root, projectSkillScope)
	}

	for _, location := range cfg.Locations {
		resolved := strings.TrimSpace(location)
		if resolved == "" {
			continue
		}
		if !filepath.IsAbs(resolved) {
			resolved = filepath.Join(projectBase, resolved)
		}
		addRoot(resolved, projectSkillScope)
	}

	for _, root := range personalRoots {
		addRoot(root, personalSkillScope)
	}

	return roots, nil
}

func detectProjectBase() (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("failed to resolve current working directory: %w", err)
	}

	current := filepath.Clean(wd)
	for {
		if pathExists(filepath.Join(current, ".git")) || hasSkillContainer(current) {
			return current, nil
		}

		parent := filepath.Dir(current)
		if parent == current {
			return wd, nil
		}
		current = parent
	}
}

func hasSkillContainer(base string) bool {
	for _, path := range []string{
		filepath.Join(base, ".github", "skills"),
		filepath.Join(base, ".claude", "skills"),
		filepath.Join(base, ".agents", "skills"),
	} {
		if pathExists(path) {
			return true
		}
	}
	return false
}

func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func loadSkill(scope string, directory string) (Skill, error) {
	skillFile := filepath.Join(directory, "SKILL.md")
	content, err := os.ReadFile(skillFile)
	if err != nil {
		return Skill{}, fmt.Errorf("failed to read skill file %q: %w", skillFile, err)
	}

	metadataText, body, err := splitFrontmatter(string(content))
	if err != nil {
		return Skill{}, fmt.Errorf("invalid SKILL.md in %q: %w", skillFile, err)
	}

	var metadata frontmatter
	if err := yaml.Unmarshal([]byte(metadataText), &metadata); err != nil {
		return Skill{}, fmt.Errorf("failed to parse skill metadata in %q: %w", skillFile, err)
	}

	name := strings.TrimSpace(metadata.Name)
	if name == "" {
		return Skill{}, fmt.Errorf("skill %q is missing required frontmatter field \"name\"", skillFile)
	}
	if name != filepath.Base(directory) {
		return Skill{}, fmt.Errorf("skill %q must match its directory name %q", name, filepath.Base(directory))
	}

	description := strings.TrimSpace(metadata.Description)
	if description == "" {
		return Skill{}, fmt.Errorf("skill %q is missing required frontmatter field \"description\"", skillFile)
	}

	files, err := listSkillFiles(directory)
	if err != nil {
		return Skill{}, err
	}

	allowedTools, err := normalizeAllowedTools(metadata.AllowedTools)
	if err != nil {
		return Skill{}, fmt.Errorf("skill %q: %w", name, err)
	}

	userInvocable := true
	if metadata.UserInvocable != nil {
		userInvocable = *metadata.UserInvocable
	}

	return Skill{
		Summary: Summary{
			Name:                   name,
			Description:            description,
			Scope:                  scope,
			ArgumentHint:           strings.TrimSpace(metadata.ArgumentHint),
			UserInvocable:          userInvocable,
			DisableModelInvocation: metadata.DisableModelInvocation,
		},
		Directory:            directory,
		InstructionsMarkdown: strings.TrimSpace(body),
		License:              strings.TrimSpace(metadata.License),
		AllowedTools:         allowedTools,
		Files:                files,
		ReferencedPaths:      extractReferencedPaths(body),
	}, nil
}

func splitFrontmatter(content string) (string, string, error) {
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	if !strings.HasPrefix(normalized, "---\n") {
		return "", "", fmt.Errorf("SKILL.md must start with YAML frontmatter")
	}

	rest := normalized[len("---\n"):]
	end := strings.Index(rest, "\n---\n")
	if end == -1 {
		return "", "", fmt.Errorf("unterminated YAML frontmatter")
	}

	return rest[:end], strings.TrimSpace(rest[end+len("\n---\n"):]), nil
}

func listSkillFiles(directory string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(directory, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == directory {
			return nil
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			return nil
		}

		relative, err := filepath.Rel(directory, path)
		if err != nil {
			return err
		}
		files = append(files, filepath.ToSlash(relative))
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list skill files in %q: %w", directory, err)
	}

	sort.Strings(files)
	return files, nil
}

func normalizeAllowedTools(value any) ([]string, error) {
	switch v := value.(type) {
	case nil:
		return nil, nil
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return nil, nil
		}
		return []string{trimmed}, nil
	case []any:
		tools := make([]string, 0, len(v))
		for _, item := range v {
			text, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("allowed-tools must contain only strings")
			}
			trimmed := strings.TrimSpace(text)
			if trimmed != "" {
				tools = append(tools, trimmed)
			}
		}
		return tools, nil
	case []string:
		tools := make([]string, 0, len(v))
		for _, item := range v {
			trimmed := strings.TrimSpace(item)
			if trimmed != "" {
				tools = append(tools, trimmed)
			}
		}
		return tools, nil
	default:
		return nil, fmt.Errorf("allowed-tools must be a string or array of strings")
	}
}

func extractReferencedPaths(body string) []string {
	matches := markdownLinkPattern.FindAllStringSubmatch(body, -1)
	seen := make(map[string]struct{})
	var paths []string

	for _, match := range matches {
		if len(match) < 2 {
			continue
		}
		target := normalizeLinkTarget(match[1])
		if target == "" || !isRelativeSkillReference(target) {
			continue
		}
		if _, exists := seen[target]; exists {
			continue
		}
		seen[target] = struct{}{}
		paths = append(paths, target)
	}

	sort.Strings(paths)
	return paths
}

func normalizeLinkTarget(target string) string {
	trimmed := strings.TrimSpace(target)
	trimmed = strings.Trim(trimmed, "<>")
	if idx := strings.IndexAny(trimmed, " \t"); idx >= 0 {
		trimmed = trimmed[:idx]
	}
	return trimmed
}

func isRelativeSkillReference(target string) bool {
	if target == "" || strings.HasPrefix(target, "#") {
		return false
	}
	if strings.Contains(target, "://") || strings.HasPrefix(target, "mailto:") {
		return false
	}
	return strings.HasPrefix(target, "./") || strings.HasPrefix(target, "../")
}

func resolveSkillPath(base string, relativePath string) (string, error) {
	resolved := filepath.Clean(filepath.Join(base, relativePath))
	relative, err := filepath.Rel(base, resolved)
	if err != nil {
		return "", err
	}
	if relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path escapes skill directory")
	}
	return resolved, nil
}

func loadResource(base string, path string) ([]loadedResource, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read referenced resource %q: %w", path, err)
	}

	if info.IsDir() {
		var resources []loadedResource
		err := filepath.WalkDir(path, func(current string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if current != path && strings.HasPrefix(d.Name(), ".") {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasPrefix(d.Name(), ".") {
				return nil
			}
			resource, err := loadFileResource(base, current)
			if err != nil {
				return err
			}
			resources = append(resources, resource)
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("failed to read referenced directory %q: %w", path, err)
		}
		sort.Slice(resources, func(i, j int) bool { return resources[i].Path < resources[j].Path })
		return resources, nil
	}

	resource, err := loadFileResource(base, path)
	if err != nil {
		return nil, err
	}
	return []loadedResource{resource}, nil
}

func loadFileResource(base string, path string) (loadedResource, error) {
	relative, err := filepath.Rel(base, path)
	if err != nil {
		return loadedResource{}, err
	}

	content, err := os.ReadFile(path)
	if err != nil {
		return loadedResource{}, fmt.Errorf("failed to read referenced resource %q: %w", path, err)
	}

	resource := loadedResource{Path: filepath.ToSlash(relative)}
	switch {
	case len(content) > maxResourceBytes:
		resource.Omitted = true
		resource.OmitReason = fmt.Sprintf("resource exceeds %d bytes", maxResourceBytes)
	case !utf8.Valid(content):
		resource.Omitted = true
		resource.OmitReason = "resource is not valid UTF-8 text"
	default:
		resource.Content = string(content)
	}

	return resource, nil
}

func escapePromptText(value string) string {
	value = strings.ReplaceAll(value, "&", "&amp;")
	value = strings.ReplaceAll(value, "<", "&lt;")
	value = strings.ReplaceAll(value, ">", "&gt;")
	return value
}
