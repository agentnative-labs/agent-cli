package main

import (
	"slices"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/config"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

func TestRegistryHasOutlineTool(t *testing.T) {
	cfg := &config.Config{Providers: map[string]config.Provider{"p": {APIKeyEnv: "AGENT_CLI_TEST_KEY"}}}
	got, ok := newRegistry(t.TempDir(), cfg, &tool.Changes{}).Get(tool.OutlineName)
	if !ok {
		t.Fatal("outline tool not registered")
	}
	if o, ok := got.(*tool.Outline); !ok || len(o.HiddenEnv) != 1 || !slices.Equal(o.HiddenEnv, cfg.SecretEnv()) {
		t.Fatalf("outline tool %+v", got)
	}
}
