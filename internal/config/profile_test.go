package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const profiled = `default_model: primary
profile: claude
providers:
  claude:
    type: claude-code
  gw:
    base_url: https://gw.example/v1
models:
  primary: gw/models-primary
  commit: gw/glm
profiles:
  claude:
    primary: claude/fable
    worker: claude/sonnet
    strong: claude/opus
  gateway:
    primary: gw/claude-fable
    worker: gw/deepseek
`

func selected(t *testing.T, src, flag, stateDir string) *Config {
	t.Helper()
	cfg := parse(t, src)
	if err := cfg.SelectProfile(flag, stateDir, ""); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func writeState(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, profileStateFile), []byte(name+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestProfileResolutionOrder(t *testing.T) {
	cfg := selected(t, profiled, "", "")
	cases := []struct{ ref, want string }{
		{"primary", "claude/fable"}, // in both: the profile wins
		{"worker", "claude/sonnet"},
		{"commit", "gw/glm"},
		{"gw/direct/id", "gw/direct/id"},
	}
	for _, tc := range cases {
		m, err := cfg.ResolveModel(tc.ref)
		if err != nil || m.Ref() != tc.want {
			t.Fatalf("%s: %v %v, want %s", tc.ref, m.Ref(), err, tc.want)
		}
	}
	if _, err := cfg.ResolveModel("nope"); err == nil || err.Error() != `unknown model "nope": not an alias and not in provider/model-id form` {
		t.Fatalf("unknown alias: %v", err)
	}
	cfg = selected(t, strings.Replace(profiled, "profile: claude\n", "", 1), "", "")
	if m, _ := cfg.ResolveModel("primary"); cfg.Active != "" || cfg.ActiveSource != SourceNone || m.Ref() != "gw/models-primary" {
		t.Fatalf("no active profile: %q %q %s", cfg.Active, cfg.ActiveSource, m.Ref())
	}
	if _, err := cfg.ResolveModel("worker"); err == nil {
		t.Fatal("an inactive profile's alias resolved")
	}
}

func TestProfileSourcePrecedence(t *testing.T) {
	state := t.TempDir()
	if cfg := selected(t, profiled, "", state); cfg.Active != "claude" || cfg.ActiveSource != SourceConfig || cfg.Pinned() {
		t.Fatalf("config default: %q %q", cfg.Active, cfg.ActiveSource)
	}
	writeState(t, state, "gateway")
	if cfg := selected(t, profiled, "", state); cfg.Active != "gateway" || cfg.ActiveSource != SourceState || cfg.Pinned() {
		t.Fatalf("state: %q %q", cfg.Active, cfg.ActiveSource)
	}
	t.Setenv(EnvProfile, "claude")
	if cfg := selected(t, profiled, "", state); cfg.Active != "claude" || cfg.ActiveSource != SourceEnv || !cfg.Pinned() {
		t.Fatalf("env: %q %q", cfg.Active, cfg.ActiveSource)
	}
	if cfg := selected(t, profiled, "gateway", state); cfg.Active != "gateway" || cfg.ActiveSource != SourceFlag || !cfg.Pinned() {
		t.Fatalf("flag: %q %q", cfg.Active, cfg.ActiveSource)
	}
	t.Setenv(EnvProfile, "zzz")
	for _, source := range []string{SourceFlag, SourceEnv} {
		flag := ""
		if source == SourceFlag {
			flag = "zzz"
		}
		err := parse(t, profiled).SelectProfile(flag, state, "")
		if want := `profile "zzz" (` + source + `) does not exist; available: claude, gateway`; err == nil || err.Error() != want {
			t.Fatalf("%s: %v", source, err)
		}
	}
	if _, err := Parse([]byte(strings.Replace(profiled, "profile: claude", "profile: zzz", 1))); err == nil || !strings.Contains(err.Error(), `profile "zzz" (config default) does not exist; available: claude, gateway`) {
		t.Fatalf("config default: %v", err)
	}
}

func TestStaleStateFallsBack(t *testing.T) {
	state := t.TempDir()
	writeState(t, state, "gone")
	cfg := selected(t, profiled, "", state)
	want := `profile "gone" in ` + filepath.Join(state, profileStateFile) + ` does not exist and is ignored; available: claude, gateway`
	if cfg.Active != "claude" || cfg.ActiveSource != SourceConfig || !reflect.DeepEqual(cfg.Warnings[len(cfg.Warnings)-1:], []string{want}) {
		t.Fatalf("%q %q %q", cfg.Active, cfg.ActiveSource, cfg.Warnings)
	}
}

func TestUnusableStateFallsThrough(t *testing.T) {
	for _, content := range []string{"", " \n\t\n"} {
		state := t.TempDir()
		writeState(t, state, content)
		if cfg := selected(t, profiled, "", state); cfg.Active != "claude" || cfg.ActiveSource != SourceConfig || strings.Contains(strings.Join(cfg.Warnings, "\n"), "ignored") {
			t.Fatalf("%q: %q %q %q", content, cfg.Active, cfg.ActiveSource, cfg.Warnings)
		}
	}
	state := t.TempDir()
	if err := os.Mkdir(filepath.Join(state, profileStateFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if cfg := selected(t, profiled, "", state); cfg.Active != "claude" || cfg.ActiveSource != SourceConfig {
		t.Fatalf("directory: %q %q", cfg.Active, cfg.ActiveSource)
	}
}

func TestNamesAreValidated(t *testing.T) {
	for _, tc := range []struct{ old, new, want string }{
		{"  claude:\n    primary", "  \"my profile\":\n    primary", `profiles: name "my profile"`},
		{"  gateway:\n", "  \"\":\n", `profiles: name ""`},
		{"    worker: gw/deepseek", "    \"a/b\": gw/deepseek", `profiles.gateway: name "a/b"`},
		{"    worker: gw/deepseek", "    \"w\\tx\": gw/deepseek", `profiles.gateway: name "w\tx"`},
		{"  commit: gw/glm", "  \"a b\": gw/glm", `models: name "a b"`},
		{"  commit: gw/glm", "  \"\": gw/glm", `models: name ""`},
	} {
		if _, err := Parse([]byte(strings.Replace(profiled, tc.old, tc.new, 1))); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q: %v", tc.new, err)
		}
	}
	path := machine(t, profiled, "profiles:\n  \"bad name\":\n    primary: gw/x\n")
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), filepath.Join(filepath.Dir(path), localFileName)) || !strings.Contains(err.Error(), `profiles: name "bad name"`) {
		t.Fatalf("local file: %v", err)
	}
}

func TestProfileValidation(t *testing.T) {
	for _, tc := range []struct{ value, want string }{
		{"worker", `profiles.gateway.strong: "worker" names a profile alias; profile values must be a models alias or a provider/model-id reference`},
		{"just-a-name", `profiles.gateway.strong: "just-a-name" is not in provider/model-id form`},
	} {
		src := strings.Replace(profiled, "    worker: gw/deepseek\n", "    worker: gw/deepseek\n    strong: "+tc.value+"\n", 1)
		if _, err := Parse([]byte(src)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: %v", tc.value, err)
		}
	}
	cfg := parse(t, profiled+"  third:\n    other: gw/x\n")
	want := []string{
		"profile claude lacks other, which other profiles define",
		"profile gateway lacks other, strong, which other profiles define",
		"profile third lacks primary, strong, worker, which other profiles define",
	}
	if !reflect.DeepEqual(cfg.Warnings, want) {
		t.Fatalf("warnings %q", cfg.Warnings)
	}
}

func TestNoProfilesUnaffected(t *testing.T) {
	cfg := selected(t, sample, "", t.TempDir())
	if cfg.Active != "" || len(cfg.Warnings) != 0 || !reflect.DeepEqual(cfg.Aliases(), []string{"sonnet"}) {
		t.Fatalf("%q %q %v", cfg.Active, cfg.Warnings, cfg.Aliases())
	}
	if got := cfg.ProfileSummary(); !reflect.DeepEqual(got, []string{"profile: none (none)"}) {
		t.Fatalf("summary %q", got)
	}
}

func TestAliasesFollowProfile(t *testing.T) {
	if got := selected(t, profiled, "", "").Aliases(); !reflect.DeepEqual(got, []string{"commit", "primary", "strong", "worker"}) {
		t.Fatalf("claude %v", got)
	}
	if got := selected(t, profiled, "gateway", "").Aliases(); !reflect.DeepEqual(got, []string{"commit", "primary", "worker"}) {
		t.Fatalf("gateway %v", got)
	}
}

func TestSwitchAndClearProfile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, fileName)
	if err := os.WriteFile(path, []byte(profiled), 0o600); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(t.TempDir(), "nested", appDir)
	if err := SwitchProfile(path, state, "zzz"); err == nil || !strings.Contains(err.Error(), "available: claude, gateway") {
		t.Fatalf("unknown name: %v", err)
	}
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Fatal("an unknown name created the state directory")
	}
	if err := SwitchProfile(path, state, "gateway"); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(state)
	data, _ := os.ReadFile(filepath.Join(state, profileStateFile))
	fi, err := os.Stat(filepath.Join(state, profileStateFile))
	if err != nil || len(entries) != 1 || string(data) != "gateway\n" || fi.Mode().Perm() != 0o600 {
		t.Fatalf("entries %v data %q err %v", entries, data, err)
	}
	if err := ClearProfile(state); err != nil {
		t.Fatal(err)
	}
	if err := ClearProfile(state); err != nil {
		t.Fatalf("clearing twice: %v", err)
	}
	if entries, _ := os.ReadDir(state); len(entries) != 0 {
		t.Fatalf("left %v", entries)
	}
}

func TestProfileSummary(t *testing.T) {
	got := selected(t, profiled, "gateway", "").ProfileSummary()
	want := []string{
		"profile: gateway (flag)",
		"  claude", "    primary: claude/fable", "    strong: claude/opus", "    worker: claude/sonnet",
		"* gateway", "    primary: gw/claude-fable", "    worker: gw/deepseek",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("summary %q", got)
	}
}
