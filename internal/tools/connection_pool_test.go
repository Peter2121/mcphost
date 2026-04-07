package tools

import (
	"testing"
)

func TestMergedEnvironmentPreservesHostEnvAndAppliesOverrides(t *testing.T) {
	t.Parallel()

	env := mergedEnvironment(
		[]string{
			"HOST_ONLY=from-host",
			"SHARED=host-value",
		},
		map[string]string{
			"CONFIG_ONLY": "from-config",
			"SHARED":      "config-value",
		},
	)

	values := make(map[string]string, len(env))
	for _, entry := range env {
		key, value, found := splitEnvEntry(entry)
		if !found {
			t.Fatalf("expected valid env entry, got %q", entry)
		}
		values[key] = value
	}

	if values["HOST_ONLY"] != "from-host" {
		t.Fatalf("expected host env to be preserved, got %q", values["HOST_ONLY"])
	}
	if values["CONFIG_ONLY"] != "from-config" {
		t.Fatalf("expected config env to be included, got %q", values["CONFIG_ONLY"])
	}
	if values["SHARED"] != "config-value" {
		t.Fatalf("expected config env to override host env, got %q", values["SHARED"])
	}
}

func splitEnvEntry(entry string) (string, string, bool) {
	for i := 0; i < len(entry); i++ {
		if entry[i] == '=' {
			return entry[:i], entry[i+1:], true
		}
	}
	return "", "", false
}
