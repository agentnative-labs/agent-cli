package main

import (
	"slices"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/config"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

func TestRegistryHasWebFetchTool(t *testing.T) {
	cfg := &config.Config{Providers: map[string]config.Provider{"p": {APIKeyEnv: "AGENT_CLI_TEST_KEY"}}}
	got, ok := newRegistry(t.TempDir(), cfg, &tool.Changes{}).Get(tool.WebFetchName)
	if !ok {
		t.Fatal("webfetch tool not registered")
	}
	if w, ok := got.(tool.WebFetch); !ok || len(w.HiddenEnv) != 1 || !slices.Equal(w.HiddenEnv, cfg.SecretEnv()) {
		t.Fatalf("webfetch tool %+v", got)
	}
}
