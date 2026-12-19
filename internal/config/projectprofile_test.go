package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func selectedIn(t *testing.T, flag, state, root string) *Config {
	t.Helper()
	cfg := parse(t, profiled)
	if err := cfg.SelectProfile(flag, state, root); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func profileConfigFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), fileName)
	if err := os.WriteFile(path, []byte(profiled), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestProjectProfilePrecedence(t *testing.T) {
	t.Setenv(EnvProfile, "")
	path, state, root := profileConfigFile(t), t.TempDir(), "/work/repo"
	writeState(t, state, "claude")
	if err := SwitchProjectProfile(path, state, root, "gateway"); err != nil {
		t.Fatal(err)
	}
	if cfg := selectedIn(t, "", state, root); cfg.Active != "gateway" || cfg.ActiveSource != SourceProject || cfg.Pinned() {
		t.Fatalf("project: %q %q", cfg.Active, cfg.ActiveSource)
	}
	if cfg := selectedIn(t, "", state, ""); cfg.Active != "claude" || cfg.ActiveSource != SourceState {
		t.Fatalf("no root: %q %q", cfg.Active, cfg.ActiveSource)
	}
	if cfg := selectedIn(t, "", "", root); cfg.ActiveSource != SourceConfig {
		t.Fatalf("no state dir: %q", cfg.ActiveSource)
	}
	t.Setenv(EnvProfile, "claude")
	if cfg := selectedIn(t, "", state, root); cfg.Active != "claude" || cfg.ActiveSource != SourceEnv {
		t.Fatalf("env: %q %q", cfg.Active, cfg.ActiveSource)
	}
	t.Setenv(EnvProfile, "")
	if err := SwitchProjectProfile(path, state, root, "claude"); err != nil {
		t.Fatal(err)
	}
	if cfg := selectedIn(t, "gateway", state, root); cfg.Active != "gateway" || cfg.ActiveSource != SourceFlag {
		t.Fatalf("flag: %q %q", cfg.Active, cfg.ActiveSource)
	}
}

func TestStaleProjectProfileFallsThrough(t *testing.T) {
	t.Setenv(EnvProfile, "")
	state, root := t.TempDir(), "/work/repo"
	writeState(t, state, "gateway")
	file := projectFile(state, root)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("gone\n"+root+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := selectedIn(t, "", state, root)
	want := `profile "gone" in ` + file + ` (project /work/repo) does not exist and is ignored; available: claude, gateway`
	if cfg.Active != "gateway" || cfg.ActiveSource != SourceState || cfg.Warnings[len(cfg.Warnings)-1] != want {
		t.Fatalf("%q %q %q", cfg.Active, cfg.ActiveSource, cfg.Warnings)
	}
}

func TestProjectProfilesAreIsolated(t *testing.T) {
	t.Setenv(EnvProfile, "")
	path, state := profileConfigFile(t), t.TempDir()
	if err := SwitchProjectProfile(path, state, "/work/one", "gateway"); err != nil {
		t.Fatal(err)
	}
	if cfg := selectedIn(t, "", state, "/work/two"); cfg.Active != "claude" || cfg.ActiveSource != SourceConfig {
		t.Fatalf("other root: %q %q", cfg.Active, cfg.ActiveSource)
	}
	if projectFile(state, "/work/one") == projectFile(state, "/work/two") {
		t.Fatal("two roots share a file")
	}
}

func TestSwitchAndClearProjectProfile(t *testing.T) {
	path, root := profileConfigFile(t), "/work/repo"
	state := filepath.Join(t.TempDir(), "nested", appDir)
	if err := SwitchProjectProfile(path, state, root, "zzz"); err == nil || !strings.Contains(err.Error(), "available: claude, gateway") {
		t.Fatalf("unknown name: %v", err)
	}
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Fatal("an unknown name created the state directory")
	}
	if err := SwitchProjectProfile(path, state, root, "gateway"); err != nil {
		t.Fatal(err)
	}
	file := projectFile(state, root)
	data, _ := os.ReadFile(file)
	fi, err := os.Stat(file)
	entries, _ := os.ReadDir(filepath.Dir(file))
	if err != nil || string(data) != "gateway\n"+root+"\n" || fi.Mode().Perm() != 0o600 || len(entries) != 1 || len(filepath.Base(file)) != projectKeyLen {
		t.Fatalf("file %s data %q err %v entries %v", file, data, err, entries)
	}
	for range 2 {
		if err := ClearProjectProfile(state, root); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("project file left: %v", err)
	}
}
