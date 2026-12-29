package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const shared = `default_model: primary
default_agent: architect
profile: gateway
providers:
  claude:
    type: claude-code
  public:
    base_url: https://public.example/v1
    api_key_env: PUBLIC_KEY
    headers:
      X-Team: shared
models:
  commit: llm-gateway/glm
  keep: public/keep
context:
  public/keep: 1000
  llm-gateway/glm: 2000
profiles:
  claude:
    primary: claude/fable
  gateway:
    primary: llm-gateway/claude-fable
    worker: llm-gateway/deepseek
guard:
  command: shared-guard
  timeout: 4s
limits:
  max_steps: 7
  max_reviews: 5
  bash_timeout: 1m
`

const local = `default_agent: coder
providers:
  llm-gateway:
    base_url: https://gw.example/v1
  public:
    base_url: https://mirror.example/v1
models:
  commit: llm-gateway/glm-local
context:
  llm-gateway/glm: 3000
profiles:
  claude:
    worker: claude/sonnet
  gateway:
    worker: llm-gateway/deepseek-local
guard:
  timeout: 9s
limits:
  bash_timeout: 2m
  max_reviews: 1
`

// machine writes the shared config and, when local is not empty, the overlay next to it.
func machine(t *testing.T, main, local string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, fileName)
	if err := os.WriteFile(path, []byte(main), 0o600); err != nil {
		t.Fatal(err)
	}
	if local != "" {
		if err := os.WriteFile(filepath.Join(dir, localFileName), []byte(local), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func TestOverlayMergeRules(t *testing.T) {
	path := machine(t, shared, local)
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.LocalPath != filepath.Join(filepath.Dir(path), localFileName) {
		t.Fatalf("local path %q", cfg.LocalPath)
	}
	if cfg.DefaultModel != "primary" || cfg.DefaultAgent != "coder" || cfg.Profile != "gateway" {
		t.Fatalf("scalars %q %q %q", cfg.DefaultModel, cfg.DefaultAgent, cfg.Profile)
	}
	if want := (Guard{Command: "shared-guard", Timeout: 9 * time.Second}); cfg.Guard != want {
		t.Fatalf("guard %+v", cfg.Guard)
	}
	if cfg.Limits.MaxSteps != 7 || cfg.Limits.MaxReviews != 1 || cfg.Limits.BashTimeout != 2*time.Minute || cfg.Limits.StreamIdleTimeout != defaultStreamIdleTimeout {
		t.Fatalf("limits %+v", cfg.Limits)
	}
	if want := map[string]string{"commit": "llm-gateway/glm-local", "keep": "public/keep"}; !reflect.DeepEqual(cfg.Models, want) {
		t.Fatalf("models %v", cfg.Models)
	}
	if want := map[string]int{"public/keep": 1000, "llm-gateway/glm": 3000}; !reflect.DeepEqual(cfg.Context, want) {
		t.Fatalf("context %v", cfg.Context)
	}
	want := map[string]map[string]string{
		"claude":  {"primary": "claude/fable", "worker": "claude/sonnet"},
		"gateway": {"primary": "llm-gateway/claude-fable", "worker": "llm-gateway/deepseek-local"},
	}
	if !reflect.DeepEqual(cfg.Profiles, want) {
		t.Fatalf("profiles %v", cfg.Profiles)
	}
	// A local provider entry replaces the shared one whole: no api_key_env or headers survive.
	if p := cfg.Providers["public"]; p.BaseURL != "https://mirror.example/v1" || p.APIKeyEnv != "" || len(p.Headers) != 0 || p.Type != ProviderOpenAI {
		t.Fatalf("public %+v", p)
	}
	if err := cfg.SelectProfile("", "", ""); err != nil {
		t.Fatal(err)
	}
	if m, err := cfg.ResolveModel("primary"); err != nil || m.Provider.BaseURL != "https://gw.example/v1" {
		t.Fatalf("a provider defined only locally: %+v %v", m, err)
	}
}

func TestOverlayMissingOnAnotherMachine(t *testing.T) {
	cfg, err := Load(machine(t, shared, ""))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.LocalPath != "" {
		t.Fatalf("local path %q", cfg.LocalPath)
	}
	if err := cfg.SelectProfile("", "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.ResolveModel("primary"); err == nil || err.Error() != `model "primary": unknown provider "llm-gateway"` {
		t.Fatalf("err %v", err)
	}
}

func TestOverlayErrorsNameTheFile(t *testing.T) {
	path := machine(t, shared, "providers:\n  x:\n    base_url: u\n    colour: red\n")
	localPath := filepath.Join(filepath.Dir(path), localFileName)
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "config "+localPath+":") || !strings.Contains(err.Error(), "colour") {
		t.Fatalf("unknown key: %v", err)
	}
	path = machine(t, strings.Replace(shared, "default_model: primary\n", "", 1), "default_agent: coder\n")
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "with "+filepath.Join(filepath.Dir(path), localFileName)) {
		t.Fatalf("merged check: %v", err)
	}
	path = machine(t, shared, "profiles:\n  gateway:\n    strong: worker\n")
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), `profiles.gateway.strong: "worker" names a profile alias`) {
		t.Fatalf("profile alias value from the local file: %v", err)
	}
}

func TestOverlayWarningsNameTheFiles(t *testing.T) {
	const lacks = ": profile claude lacks worker, which other profiles define"
	if cfg, err := Load(machine(t, shared, local)); err != nil || len(cfg.Warnings) != 0 {
		t.Fatalf("complete profiles: %q %v", cfg.Warnings, err)
	}
	path := machine(t, shared, "")
	if cfg, err := Load(path); err != nil || !reflect.DeepEqual(cfg.Warnings, []string{"config " + path + lacks}) {
		t.Fatalf("main only: %q %v", cfg.Warnings, err)
	}
	path = machine(t, shared, "providers:\n  llm-gateway:\n    base_url: https://gw.example/v1\n")
	cfg, err := Load(path)
	if err != nil || !reflect.DeepEqual(cfg.Warnings, []string{"config " + path + " with " + cfg.LocalPath + lacks}) {
		t.Fatalf("merged: %q %v", cfg.Warnings, err)
	}
}

func TestOverlayWithoutDocumentIsIgnored(t *testing.T) {
	for _, content := range []string{"", " \n\t\n", "# profile: b\n\n# nothing\n"} {
		path := machine(t, sample, "")
		if err := os.WriteFile(filepath.Join(filepath.Dir(path), localFileName), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if cfg, err := Load(path); err != nil || cfg.LocalPath != "" || len(cfg.Warnings) != 0 {
			t.Fatalf("%q: %v %q", content, err, cfg.Warnings)
		}
	}
	path := machine(t, "", "")
	if _, err := Load(path); err == nil {
		t.Fatal("an empty main file must stay an error")
	}
}

func TestOverlayZeroValuesDoNotOverride(t *testing.T) {
	path := machine(t, shared, "profile: \"\"\ndefault_agent: \"\"\nguard:\n  timeout: 0s\nlimits:\n  max_steps: 0\n")
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Profile != "gateway" || cfg.DefaultAgent != "architect" || cfg.Guard.Timeout != 4*time.Second || cfg.Limits.MaxSteps != 7 {
		t.Fatalf("%q %q %+v %+v", cfg.Profile, cfg.DefaultAgent, cfg.Guard, cfg.Limits)
	}
}

func TestOverlayReplacesProviderWholeIncludingAppendFlag(t *testing.T) {
	const main = "default_model: m/x\nproviders:\n  m:\n    type: claude-code\n    append_system_prompt: false\n"
	path := machine(t, main, "providers:\n  m:\n    type: claude-code\n    command: other\n")
	cfg, err := Load(path)
	if err != nil || !cfg.Providers["m"].AppendsSystemPrompt() || cfg.Providers["m"].Command != "other" {
		t.Fatalf("a replaced entry must not keep the shared flag: %+v %v", cfg.Providers["m"], err)
	}
	path = machine(t, strings.Replace(main, "false", "true", 1), "providers:\n  m:\n    type: claude-code\n    append_system_prompt: false\n")
	if cfg, err = Load(path); err != nil || cfg.Providers["m"].AppendsSystemPrompt() {
		t.Fatalf("a local false must survive the merge: %+v %v", cfg.Providers["m"], err)
	}
}
