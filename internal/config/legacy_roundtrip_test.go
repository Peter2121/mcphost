package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/spf13/viper"
)

func TestLegacyCommandStringOrArray(t *testing.T) {
	tests := []struct {
		name string
		json string
		want []string
	}{
		{
			name: "string command with args",
			json: `{"command":"/bin/srv","args":["--a","b"]}`,
			want: []string{"/bin/srv", "--a", "b"},
		},
		{
			name: "single-element array with args (re-marshalled legacy config)",
			json: `{"type":"","command":["/bin/srv"],"args":["--a","b"]}`,
			want: []string{"/bin/srv", "--a", "b"},
		},
		{
			name: "full array command is kept as is",
			json: `{"command":["/bin/srv","--x"],"args":["--ignored"]}`,
			want: []string{"/bin/srv", "--x"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var s MCPServerConfig
			if err := json.Unmarshal([]byte(tt.json), &s); err != nil {
				t.Fatalf("Unmarshal: %v", err)
			}
			if !reflect.DeepEqual(s.Command, tt.want) {
				t.Errorf("Command = %q, want %q", s.Command, tt.want)
			}
			if s.Type != "local" {
				t.Errorf("Type = %q, want local", s.Type)
			}
			if got := s.GetTransportType(); got != "stdio" {
				t.Errorf("GetTransportType() = %q, want stdio", got)
			}
		})
	}
}

func TestLegacyCommandInvalidType(t *testing.T) {
	var s MCPServerConfig
	if err := json.Unmarshal([]byte(`{"command":42}`), &s); err == nil {
		t.Fatal("expected error for numeric command")
	}
}

// TestLegacyConfigSurvivesCloneRoundTrip reproduces the sub-agent config clone:
// load a legacy-format file through viper, marshal it to JSON and decode it back.
func TestLegacyConfigSurvivesCloneRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp.json")
	content := `{
  "mcpServers": {
    "erp": {
      "command": "/usr/local/sbin/mcp-graphql-forge",
      "args": ["--forgeConfig", "/usr/local/etc/forge/erp"],
      "env": {}
    },
    "files": {"type": "builtin", "name": "fs", "options": {"allowed_directories": ["/tmp"]}}
  }
}`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.SetConfigFile(path)
	if err := viper.ReadInConfig(); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadAndValidateConfig()
	if err != nil {
		t.Fatalf("LoadAndValidateConfig: %v", err)
	}

	encoded, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var clone Config
	if err := json.Unmarshal(encoded, &clone); err != nil {
		t.Fatalf("clone round trip failed: %v", err)
	}

	want := []string{"/usr/local/sbin/mcp-graphql-forge", "--forgeConfig", "/usr/local/etc/forge/erp"}
	if got := clone.MCPServers["erp"].Command; !reflect.DeepEqual(got, want) {
		t.Errorf("cloned erp Command = %q, want %q", got, want)
	}
	erp := clone.MCPServers["erp"]
	if got := erp.GetTransportType(); got != "stdio" {
		t.Errorf("cloned erp transport = %q, want stdio", got)
	}
	if got := clone.MCPServers["files"].Name; got != "fs" {
		t.Errorf("cloned builtin name = %q, want fs", got)
	}
}
