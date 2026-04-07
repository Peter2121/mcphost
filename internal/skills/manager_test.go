package skills

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"charm.land/fantasy"
	"github.com/mark3labs/mcphost/internal/config"
)

func TestManagerDiscoversProjectAndPersonalSkills(t *testing.T) {
	projectDir := t.TempDir()
	homeDir := t.TempDir()

	writeSkill(t, filepath.Join(projectDir, ".agents", "skills", "repo-skill"), `---
name: repo-skill
description: Repository skill
---

Use the [helper](./helper.txt) file when relevant.
`, map[string]string{
		"helper.txt": "repo helper",
	})
	writeSkill(t, filepath.Join(homeDir, ".copilot", "skills", "user-skill"), `---
name: user-skill
description: User skill
disable-model-invocation: true
---

User instructions.
`, nil)

	withWorkingDir(t, projectDir)
	withHomeDir(t, homeDir)

	manager, err := NewManager(config.SkillsConfig{})
	if err != nil {
		t.Fatalf("NewManager returned error: %v", err)
	}

	if got := manager.SkillNames(); len(got) != 2 || got[0] != "repo-skill" || got[1] != "user-skill" {
		t.Fatalf("unexpected discovered skills: %v", got)
	}

	prompt := manager.PromptSection()
	if !strings.Contains(prompt, "<name>repo-skill</name>") {
		t.Fatalf("expected repo-skill metadata in prompt, got %q", prompt)
	}
	if !strings.Contains(prompt, "<manual_only>true</manual_only>") {
		t.Fatalf("expected manual_only flag in prompt, got %q", prompt)
	}

	tool := manager.Tools()[0]
	result, err := tool.Run(context.Background(), toolCall(`{"skill":"repo-skill"}`))
	if err != nil {
		t.Fatalf("tool run failed: %v", err)
	}

	var loaded loadedSkill
	if err := json.Unmarshal([]byte(result.Content), &loaded); err != nil {
		t.Fatalf("failed to decode tool result: %v", err)
	}

	if loaded.Name != "repo-skill" {
		t.Fatalf("expected repo-skill, got %q", loaded.Name)
	}
	if len(loaded.ReferencedResources) != 1 || loaded.ReferencedResources[0].Content != "repo helper" {
		t.Fatalf("expected referenced helper content, got %+v", loaded.ReferencedResources)
	}
}

func TestManagerFilteringAndDisableFlag(t *testing.T) {
	projectDir := t.TempDir()
	homeDir := t.TempDir()

	writeSkill(t, filepath.Join(projectDir, ".github", "skills", "alpha"), `---
name: alpha
description: Alpha skill
---

Alpha instructions.
`, nil)
	writeSkill(t, filepath.Join(projectDir, ".github", "skills", "beta"), `---
name: beta
description: Beta skill
---

Beta instructions.
`, nil)

	withWorkingDir(t, projectDir)
	withHomeDir(t, homeDir)

	manager, err := NewManager(config.SkillsConfig{
		AllowedSkills: []string{"beta"},
	})
	if err != nil {
		t.Fatalf("NewManager returned error: %v", err)
	}

	if got := manager.SkillNames(); len(got) != 1 || got[0] != "beta" {
		t.Fatalf("unexpected allowed skill set: %v", got)
	}

	disabled, err := NewManager(config.SkillsConfig{
		Enabled: boolPtr(false),
	})
	if err != nil {
		t.Fatalf("NewManager returned error: %v", err)
	}

	if len(disabled.SkillNames()) != 0 {
		t.Fatalf("expected no skills when disabled, got %v", disabled.SkillNames())
	}
	if disabled.PromptSection() != "" {
		t.Fatalf("expected no prompt section when disabled, got %q", disabled.PromptSection())
	}
	if disabled.Tools() != nil {
		t.Fatalf("expected no tool when disabled")
	}
}

func TestManagerRejectsEscapingReferencedResource(t *testing.T) {
	projectDir := t.TempDir()
	homeDir := t.TempDir()

	writeSkill(t, filepath.Join(projectDir, ".agents", "skills", "escape-test"), `---
name: escape-test
description: Escape test
---

Load [outside](../secret.txt).
`, nil)

	withWorkingDir(t, projectDir)
	withHomeDir(t, homeDir)

	manager, err := NewManager(config.SkillsConfig{})
	if err != nil {
		t.Fatalf("NewManager returned error: %v", err)
	}

	tool := manager.Tools()[0]
	result, err := tool.Run(context.Background(), toolCall(`{"skill":"escape-test"}`))
	if err != nil {
		t.Fatalf("tool run failed: %v", err)
	}
	if !result.IsError {
		t.Fatalf("expected error response when resource escapes skill directory")
	}
}

func toolCall(input string) fantasy.ToolCall {
	return fantasy.ToolCall{Input: input}
}

func writeSkill(t *testing.T, directory string, skillMarkdown string, extraFiles map[string]string) {
	t.Helper()
	if err := os.MkdirAll(directory, 0o755); err != nil {
		t.Fatalf("failed to create skill directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(directory, "SKILL.md"), []byte(skillMarkdown), 0o644); err != nil {
		t.Fatalf("failed to write SKILL.md: %v", err)
	}
	for relativePath, content := range extraFiles {
		target := filepath.Join(directory, relativePath)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatalf("failed to create resource directory: %v", err)
		}
		if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
			t.Fatalf("failed to write resource %q: %v", relativePath, err)
		}
	}
}

func withWorkingDir(t *testing.T, path string) {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("failed to get wd: %v", err)
	}
	if err := os.Chdir(path); err != nil {
		t.Fatalf("failed to chdir: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(wd)
	})
}

func withHomeDir(t *testing.T, path string) {
	t.Helper()
	oldHome := os.Getenv("HOME")
	if err := os.Setenv("HOME", path); err != nil {
		t.Fatalf("failed to set HOME: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Setenv("HOME", oldHome)
	})
}

func boolPtr(v bool) *bool {
	return &v
}
