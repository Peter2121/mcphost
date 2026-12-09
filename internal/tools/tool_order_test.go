package tools

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcphost/internal/config"
)

// TestLoadToolsDeterministicOrder checks that tools are always returned in the
// same order (servers sorted by name), so the prompt prefix stays stable across
// processes and can be reused by the model server's prompt cache.
func TestLoadToolsDeterministicOrder(t *testing.T) {
	names := []string{"e-srv", "a-srv", "d-srv", "b-srv", "c-srv"}
	cfg := &config.Config{MCPServers: map[string]config.MCPServerConfig{}}
	for _, n := range names {
		cfg.MCPServers[n] = config.MCPServerConfig{Type: "builtin", Name: "todo"}
	}

	load := func() []string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		manager := NewMCPToolManager()
		defer manager.Close()
		if err := manager.LoadTools(ctx, cfg); err != nil {
			t.Fatalf("LoadTools: %v", err)
		}
		var out []string
		for _, tool := range manager.GetTools() {
			out = append(out, tool.Info().Name)
		}
		return out
	}

	first := load()
	if len(first) == 0 {
		t.Fatal("no tools loaded")
	}

	var servers []string
	for _, name := range first {
		server, _, _ := strings.Cut(name, "__")
		if len(servers) == 0 || servers[len(servers)-1] != server {
			servers = append(servers, server)
		}
	}
	if want := slices.Sorted(slices.Values(names)); !slices.Equal(servers, want) {
		t.Fatalf("server order = %v, want %v", servers, want)
	}

	for i := 0; i < 5; i++ {
		if got := load(); !slices.Equal(got, first) {
			t.Fatalf("run %d: tool order changed:\n got  %v\n want %v", i, got, first)
		}
	}
}
