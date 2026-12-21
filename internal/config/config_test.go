package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const sample = `default_model: sonnet
providers:
  openrouter:
    base_url: https://openrouter.ai/api/v1
    api_key_env: AGENT_CLI_TEST_KEY
    headers:
      X-Title: agent-cli ${AGENT_CLI_TEST_TITLE}
models:
  sonnet: openrouter/anthropic/claude-sonnet
limits:
  max_steps: 7
`

func parse(t *testing.T, s string) *Config {
	t.Helper()
	cfg, err := Parse([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestDefaults(t *testing.T) {
	cfg := parse(t, sample)
	if cfg.Guard.Command != defaultGuardCommand || cfg.Guard.Timeout != 10*time.Second {
		t.Fatalf("guard %+v", cfg.Guard)
	}
	want := Limits{MaxSteps: 7, MaxReviews: defaultMaxReviews, StreamIdleTimeout: 180 * time.Second, BashTimeout: 120 * time.Second, BashMaxTimeout: 30 * time.Minute}
	if cfg.Limits != want {
		t.Fatalf("limits %+v", cfg.Limits)
	}
	if cfg.Limits.MaxReviews != 3 {
		t.Fatalf("max reviews %d", cfg.Limits.MaxReviews)
	}
	cfg = parse(t, sample+"guard:\n  timeout: 3s\n")
	if cfg.Guard.Timeout != 3*time.Second {
		t.Fatalf("timeout %s", cfg.Guard.Timeout)
	}
}

func TestResolveModel(t *testing.T) {
	cfg := parse(t, sample)
	cases := []struct{ ref, provider, id string }{
		{"sonnet", "openrouter", "anthropic/claude-sonnet"},
		{"openrouter/google/gemini/pro", "openrouter", "google/gemini/pro"},
	}
	for _, tc := range cases {
		m, err := cfg.ResolveModel(tc.ref)
		if err != nil {
			t.Fatal(err)
		}
		if m.ProviderName != tc.provider || m.ID != tc.id || m.Provider.BaseURL == "" {
			t.Fatalf("%s: %+v", tc.ref, m)
		}
	}
	for _, ref := range []string{"opus", "other/model", "openrouter/"} {
		if _, err := cfg.ResolveModel(ref); err == nil {
			t.Fatalf("%s: expected error", ref)
		}
	}
}

func TestStrictKeys(t *testing.T) {
	for _, s := range []string{sample + "unknown: 1\n", strings.Replace(sample, "base_url", "baseurl", 1)} {
		if _, err := Parse([]byte(s)); err == nil {
			t.Fatalf("expected error for:\n%s", s)
		}
	}
	if _, err := Parse([]byte("providers: {}\n")); err == nil {
		t.Fatal("expected error for missing default_model")
	}
}

func TestProviderTypes(t *testing.T) {
	const head = "default_model: haiku\nmodels:\n  haiku: claude/haiku\nproviders:\n  openrouter:\n    base_url: https://openrouter.ai/api/v1\n"
	cfg := parse(t, head+`  claude:
    type: claude-code
  custom:
    type: claude-code
    command: /opt/claude/bin/claude
    append_system_prompt: false
`)
	if p := cfg.Providers["openrouter"]; p.Type != ProviderOpenAI {
		t.Fatalf("default type %q", p.Type)
	}
	m, err := cfg.ResolveModel("haiku")
	if err != nil || m.ProviderName != "claude" || m.ID != "haiku" || m.Provider.Type != ProviderClaudeCode {
		t.Fatalf("%+v %v", m, err)
	}
	if !m.Provider.AppendsSystemPrompt() || m.Provider.Command != defaultClaudeCommand {
		t.Fatalf("claude defaults %+v", m.Provider)
	}
	custom := cfg.Providers["custom"]
	if custom.AppendsSystemPrompt() || custom.Command != "/opt/claude/bin/claude" {
		t.Fatalf("custom %+v", custom)
	}
	bad := map[string]string{
		"base_url on claude-code":    "  x:\n    type: claude-code\n    base_url: http://x\n",
		"api_key_env on claude-code": "  x:\n    type: claude-code\n    api_key_env: KEY\n",
		"headers on claude-code":     "  x:\n    type: claude-code\n    headers:\n      A: b\n",
		"command on openai":          "  x:\n    base_url: http://x\n    command: claude\n",
		"append on openai":           "  x:\n    type: openai\n    base_url: http://x\n    append_system_prompt: true\n",
		"unknown type":               "  x:\n    type: codex\n",
		"openai without base_url":    "  x:\n    type: openai\n",
	}
	for name, provider := range bad {
		if _, err := Parse([]byte(head + provider)); err == nil || !strings.Contains(err.Error(), "providers.x.") {
			t.Errorf("%s: err %v", name, err)
		}
	}
}

func TestHeadersAndKey(t *testing.T) {
	const secret = "sk-very-secret-value"
	t.Setenv("AGENT_CLI_TEST_TITLE", "tests")
	t.Setenv("AGENT_CLI_TEST_KEY", "")
	p := parse(t, sample).Providers["openrouter"]
	if got := p.ExpandedHeaders()["X-Title"]; got != "agent-cli tests" {
		t.Fatalf("header %q", got)
	}
	_, err := p.APIKey()
	if err == nil || !strings.Contains(err.Error(), "AGENT_CLI_TEST_KEY") {
		t.Fatalf("err = %v", err)
	}

	t.Setenv("AGENT_CLI_TEST_KEY", secret)
	key, err := p.APIKey()
	if err != nil || key != secret {
		t.Fatalf("key err = %v", err)
	}
	cfg := parse(t, sample)
	for _, ref := range []string{"nope", "missing/x"} {
		if _, err := cfg.ResolveModel(ref); err == nil || strings.Contains(err.Error(), secret) {
			t.Fatalf("error leaks or is missing: %v", err)
		}
	}
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	path, err := DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dir, appDir, fileName); path != want {
		t.Fatalf("path %s, want %s", path, want)
	}
	_, err = Load(path)
	if err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "default_model:") {
		t.Fatalf("missing file error = %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(sample), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err != nil {
		t.Fatal(err)
	}
}

func TestContextWindow(t *testing.T) {
	cfg := parse(t, `default_model: sonnet
providers:
  openrouter:
    base_url: https://openrouter.ai/api/v1
models:
  sonnet: openrouter/anthropic/claude-sonnet
  gpt: openrouter/openai/gpt-5
context:
  sonnet: 200000
  openrouter/openai/gpt-5: 272000
  openrouter/anthropic/claude-sonnet: 1
`)
	for ref, want := range map[string]int{
		"sonnet":                  200000, // the alias as written wins over its resolved reference
		"gpt":                     272000, // an alias without an entry falls back to its resolved reference
		"openrouter/openai/gpt-5": 272000,
		"openrouter/other":        0,
		"nowhere":                 0,
	} {
		if got := cfg.ContextWindow(ref); got != want {
			t.Errorf("%s: %d, want %d", ref, got, want)
		}
	}
}
