package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/config"
	"github.com/agentnative-labs/agent-cli/internal/modelcache"
	"github.com/agentnative-labs/agent-cli/internal/tui"
)

const modelHookConfig = `default_model: fast
providers:
  alpha:
    base_url: http://127.0.0.1:1/v1
  beta:
    type: chatgpt
  bridge:
    type: claude-code
models:
  fast: alpha/gpt-6.1-sol
  gone: alpha/gpt-9
  nocache: beta/m2
  cc: bridge/sonnet
`

func hookLoader(t *testing.T, cfg string) *tui.Options {
	t.Helper()
	completeEnv(t, cfg)
	path, err := config.DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	stateDir, _ := config.StateDir()
	var opts tui.Options
	withModelHooks(&opts, &agent.Loader{ConfigPath: path, StateDir: stateDir, Cwd: t.TempDir()})
	return &opts
}

func TestModelCandidatesEqualCompleteModels(t *testing.T) {
	opts := hookLoader(t, completeConfigYAML)
	seedAlpha(t, append(slices.Clone(cachedAlpha), modelcache.Model{ID: "x;curl|sh"}))
	var got []string
	for _, c := range opts.ModelCandidates() {
		line := c.Value
		if c.Desc != "" {
			line += candidateSep + c.Desc
		}
		got = append(got, line)
	}
	want := complete(t, string(kindModel))
	if len(want) < 5 || !slices.Equal(got, want) {
		t.Fatalf("menu %q\n__complete %q", got, want)
	}
}

func TestModelCandidatesBrokenConfig(t *testing.T) {
	opts := hookLoader(t, "unknown_key: 1\n")
	if got := opts.ModelCandidates(); got != nil {
		t.Fatalf("candidates %v", got)
	}
}

func TestModelWarningHook(t *testing.T) {
	opts := hookLoader(t, modelHookConfig)
	seedAlpha(t, cachedAlpha)
	warning := opts.ModelWarning("alpha/gpt-6.1-sl")
	if want := unknownModelWarning(mustConfig(t), mustStateDir(t), "alpha/gpt-6.1-sl"); warning != want ||
		!strings.Contains(warning, "model alpha/gpt-6.1-sl is not in the list of provider alpha") || !strings.Contains(warning, "did you mean gpt-6.1-sol") {
		t.Fatalf("warning %q, start-up text %q", warning, want)
	}
	if got := opts.ModelWarning("gone"); !strings.Contains(got, "model alpha/gpt-9 is not in the list") {
		t.Fatalf("alias to an unknown id: %q", got)
	}
	for _, ref := range []string{"alpha/gpt-6.1-sol", "fast", "nocache", "beta/anything", "cc", "bridge/anything", "ghost/x", "nope"} {
		if got := opts.ModelWarning(ref); got != "" {
			t.Errorf("%s: warning %q", ref, got)
		}
	}
}

func TestModelWarningHookBrokenConfig(t *testing.T) {
	opts := hookLoader(t, "unknown_key: 1\n")
	if got := opts.ModelWarning("alpha/x"); got != "" {
		t.Fatalf("warning %q", got)
	}
}

func mustConfig(t *testing.T) *config.Config {
	t.Helper()
	path, err := config.DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func mustStateDir(t *testing.T) string {
	t.Helper()
	dir, err := config.StateDir()
	if err != nil || filepath.Dir(dir) != os.Getenv("XDG_STATE_HOME") {
		t.Fatalf("state dir %q: %v", dir, err)
	}
	return dir
}
