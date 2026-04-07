package config

import (
	"fmt"
	"strings"

	"github.com/spf13/viper"
)

// ParsePromptContent parses optional YAML frontmatter plus prompt text from a
// markdown/text prompt file. Any frontmatter values are returned as Config
// fields, while the trailing prompt body is stored in Config.Prompt.
func ParsePromptContent(content string) (*Config, error) {
	lines := strings.Split(content, "\n")

	yamlLines, promptLines := splitPromptFrontmatter(lines)

	var promptConfig Config
	if len(yamlLines) > 0 {
		yamlContent := strings.Join(yamlLines, "\n")

		frontmatterViper := viper.New()
		frontmatterViper.SetConfigType("yaml")

		if err := frontmatterViper.ReadConfig(strings.NewReader(yamlContent)); err != nil {
			return nil, fmt.Errorf("failed to parse YAML frontmatter: %v\nYAML content:\n%s", err, yamlContent)
		}

		if err := frontmatterViper.Unmarshal(&promptConfig); err != nil {
			return nil, fmt.Errorf("failed to unmarshal frontmatter config: %v", err)
		}

		applyPromptFrontmatterOverrides(frontmatterViper, &promptConfig)
	}

	prompt := strings.TrimSpace(strings.Join(promptLines, "\n"))
	if prompt != "" {
		promptConfig.Prompt = prompt
	}

	return &promptConfig, nil
}

func splitPromptFrontmatter(lines []string) ([]string, []string) {
	var yamlLines []string
	var promptLines []string
	var inFrontmatter bool
	var foundFrontmatter bool
	frontmatterEnd := -1

	for i, line := range lines {
		trimmed := strings.TrimSpace(line)

		if strings.HasPrefix(trimmed, "#") {
			continue
		}

		if trimmed == "---" && !inFrontmatter {
			inFrontmatter = true
			foundFrontmatter = true
			continue
		}

		if trimmed == "---" && inFrontmatter {
			inFrontmatter = false
			frontmatterEnd = i + 1
			continue
		}

		if inFrontmatter {
			yamlLines = append(yamlLines, line)
		}
	}

	if foundFrontmatter && frontmatterEnd != -1 && frontmatterEnd < len(lines) {
		promptLines = lines[frontmatterEnd:]
	} else if !foundFrontmatter {
		promptLines = lines
	}

	return yamlLines, promptLines
}

func applyPromptFrontmatterOverrides(frontmatterViper *viper.Viper, promptConfig *Config) {
	if providerURL := frontmatterViper.GetString("provider-url"); providerURL != "" {
		promptConfig.ProviderURL = providerURL
	}
	if providerAPIKey := frontmatterViper.GetString("provider-api-key"); providerAPIKey != "" {
		promptConfig.ProviderAPIKey = providerAPIKey
	}
	if systemPrompt := frontmatterViper.GetString("system-prompt"); systemPrompt != "" {
		promptConfig.SystemPrompt = systemPrompt
	}
	if maxSteps := frontmatterViper.GetInt("max-steps"); maxSteps != 0 {
		promptConfig.MaxSteps = maxSteps
	}
	if maxTokens := frontmatterViper.GetInt("max-tokens"); maxTokens != 0 {
		promptConfig.MaxTokens = maxTokens
	}
	if topP := frontmatterViper.GetFloat64("top-p"); topP != 0 {
		topPFloat32 := float32(topP)
		promptConfig.TopP = &topPFloat32
	}
	if topK := frontmatterViper.GetInt("top-k"); topK != 0 {
		topKInt32 := int32(topK)
		promptConfig.TopK = &topKInt32
	}
	if stopSequences := frontmatterViper.GetStringSlice("stop-sequences"); len(stopSequences) > 0 {
		promptConfig.StopSequences = stopSequences
	}
	if noExit := frontmatterViper.GetBool("no-exit"); noExit {
		promptConfig.NoExit = noExit
	}
	if tlsSkipVerify := frontmatterViper.GetBool("tls-skip-verify"); tlsSkipVerify {
		promptConfig.TLSSkipVerify = tlsSkipVerify
	}
	if frontmatterViper.IsSet("stream") {
		stream := frontmatterViper.GetBool("stream")
		promptConfig.Stream = &stream
	}
}
