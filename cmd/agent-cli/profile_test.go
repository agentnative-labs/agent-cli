package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/config"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

const profiles = `profile: a
profiles:
  a:
    primary: fake/model-a
  b:
    primary: fake/model-b
`

// profileEnv adds profiles to the test config; primary is the default model.
func profileEnv(t *testing.T, script ...llmtest.Handler) (srv *llmtest.Server, cwd, configPath string) {
	t.Helper()
	srv, cwd, home := setupWith(t, script...)
	t.Setenv("XDG_CONFIG_HOME", home)
	configPath = filepath.Join(home, "agent-cli", "config.yaml")
	cfg := fmt.Sprintf("default_model: primary\nproviders:\n  fake:\n    base_url: %s\nguard:\n  command: /usr/bin/false\n%s", srv.URL, profiles)
	if err := os.WriteFile(configPath, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	return srv, cwd, configPath
}

func runOut(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(args, strings.NewReader(""), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func stateFile() string {
	return filepath.Join(os.Getenv("XDG_STATE_HOME"), "agent-cli", "profile")
}

func TestProfileCommand(t *testing.T) {
	profileEnv(t)
	if code, out, errOut := runOut(t, cmdProfile); code != exitOK || out != "profile: a (config default)\n* a\n    primary: fake/model-a\n  b\n    primary: fake/model-b\n" {
		t.Fatalf("show: %d %q %q", code, out, errOut)
	}
	if code, out, _ := runOut(t, cmdProfile, "b"); code != exitOK || out != "stored profile: b\n" {
		t.Fatalf("set: %d %q", code, out)
	}
	data, err := os.ReadFile(stateFile())
	fi, _ := os.Stat(stateFile())
	entries, _ := os.ReadDir(filepath.Dir(stateFile()))
	if err != nil || string(data) != "b\n" || fi.Mode().Perm() != 0o600 || len(entries) != 1 {
		t.Fatalf("state %q %v %v", data, err, entries)
	}
	if code, out, _ := runOut(t, cmdProfile); code != exitOK || !strings.HasPrefix(out, "profile: b (state file)\n  a\n") {
		t.Fatalf("show after set: %q", out)
	}
	if code, _, errOut := runOut(t, cmdProfile, "zzz"); code != exitError || !strings.Contains(errOut, `profile "zzz" (requested) does not exist; available: a, b`) {
		t.Fatalf("unknown: %d %q", code, errOut)
	}
	if data, _ := os.ReadFile(stateFile()); string(data) != "b\n" {
		t.Fatalf("an unknown name changed the state: %q", data)
	}
	t.Setenv(config.EnvProfile, "a")
	if code, out, _ := runOut(t, cmdProfile); code != exitOK || !strings.HasPrefix(out, "profile: a (environment)\n") {
		t.Fatalf("env: %q", out)
	}
	if code, out, _ := runOut(t, cmdProfile, "--clear"); code != exitOK || out != "stored profile cleared\nnote: AGENT_CLI_PROFILE=a overrides the stored profile where it is set\n" {
		t.Fatalf("clear: %q", out)
	}
	if _, err := os.Stat(stateFile()); !os.IsNotExist(err) {
		t.Fatalf("state file left: %v", err)
	}
	if code, _, _ := runOut(t, cmdProfile, "--clear", "a"); code != exitUsage {
		t.Fatalf("clear with a name: %d", code)
	}
}

func TestRunProfileFlag(t *testing.T) {
	srv, cwd, _ := profileEnv(t, llmtest.TextReply("one"), llmtest.TextReply("two"), llmtest.TextReply("three"))
	if code, _, errOut := runOut(t, cmdProfile, "b"); code != exitOK {
		t.Fatal(errOut)
	}
	for _, args := range [][]string{{cmdRun, "--cwd", cwd, "hi"}, {cmdRun, "--profile", "a", "--cwd", cwd, "hi"}} {
		if code, _, errOut := runOut(t, args...); code != exitOK {
			t.Fatalf("%v: %s", args, errOut)
		}
	}
	if reqs := srv.Requests(); reqs[0].Model != "model-b" || reqs[1].Model != "model-a" {
		t.Fatalf("models %s %s", reqs[0].Model, reqs[1].Model)
	}
	if code, _, errOut := runOut(t, cmdRun, "--profile", "zzz", "--cwd", cwd, "hi"); code != exitError || !strings.Contains(errOut, `profile "zzz" (flag) does not exist`) {
		t.Fatalf("unknown flag profile: %d %q", code, errOut)
	}
	writeStale(t)
	if code, _, errOut := runOut(t, cmdRun, "--cwd", cwd, "hi"); code != exitOK || !strings.Contains(errOut, `warning: profile "gone" in `+stateFile()) {
		t.Fatalf("stale state: %d %q", code, errOut)
	}
	if srv.Requests()[2].Model != "model-a" {
		t.Fatal("a stale state file must fall back to the config default")
	}
}

func TestRunProfileFlagReachesSubagents(t *testing.T) {
	call := llmtest.Call("c1", tool.AgentName, `{"agent":"helper","prompt":"go"}`)
	srv, cwd, configPath := profileEnv(t, llmtest.ToolReply(call), llmtest.TextReply("helped"), llmtest.TextReply("done"))
	cfg := fmt.Sprintf("default_model: primary\nproviders:\n  fake:\n    base_url: %s\nguard:\n  command: /usr/bin/false\nprofile: a\nprofiles:\n  a:\n    primary: fake/model-a\n    worker: fake/worker-a\n  b:\n    primary: fake/model-b\n    worker: fake/worker-b\n", srv.URL)
	if err := os.WriteFile(configPath, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	writeAgents(t, cwd, map[string]string{"helper.md": "---\ndescription: helps\nmodel: worker\ntools: read\n---\nhelp\n"})
	if code, _, errOut := runOut(t, cmdRun, "--profile", "b", "--cwd", cwd, "hi"); code != exitOK {
		t.Fatal(errOut)
	}
	var models []string
	for _, r := range srv.Requests() {
		models = append(models, r.Model)
	}
	if fmt.Sprint(models) != "[model-b worker-b model-b]" {
		t.Fatalf("models %v", models)
	}
}

func writeStale(t *testing.T) {
	t.Helper()
	if err := os.WriteFile(stateFile(), []byte("gone\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAgentsShowsProfile(t *testing.T) {
	_, cwd, configPath := profileEnv(t)
	writeAgents(t, cwd, map[string]string{"helper.md": helperAgent})
	code, out, _ := runOut(t, cmdAgents, "--cwd", cwd)
	if code != exitOK || !strings.HasPrefix(out, "profile: a (config default)\nAgents:\n") ||
		!strings.Contains(out, "default (embedded)\n    model: primary (fake/model-a)\n") || !strings.Contains(out, "    model: fake/model-h\n") {
		t.Fatalf("agents: %q", out)
	}
	local := filepath.Join(filepath.Dir(configPath), "config.local.yaml")
	if err := os.WriteFile(local, []byte("profile: b\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, _ = runOut(t, cmdAgents, "--cwd", cwd)
	if code != exitOK || !strings.HasPrefix(out, "profile: b (config default)\nAgents:\n") || strings.Contains(out, local) || !strings.Contains(out, "model: primary (fake/model-b)") {
		t.Fatalf("agents with overlay: %q", out)
	}
	code, out, _ = runOut(t, cmdProfile)
	if code != exitOK || !strings.HasSuffix(out, "\nlocal config: "+local+"\n") || strings.Count(out, "local config:") != 1 {
		t.Fatalf("profile with overlay: %q", out)
	}
}
