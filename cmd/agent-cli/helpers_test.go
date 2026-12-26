package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/config"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

var wantEvents = []agent.EventKind{
	agent.EventRunStarted, agent.EventWaiting, agent.EventStreamingStarted, agent.EventToolStarted, agent.EventToolFinished,
	agent.EventWaiting, agent.EventStreamingStarted, agent.EventTextDelta, agent.EventRunFinished,
}

const helperAgent = "---\ndescription: answers questions\nmodel: fake/model-h\ntools: read\n---\nhelper prompt\n"

// setup writes a config pointing at a fake server scripted for one read call and a final answer.
func setup(t *testing.T) (srv *llmtest.Server, cwd, configHome string) {
	t.Helper()
	return setupWith(t,
		llmtest.ToolReply(llmtest.Call("c1", tool.ReadName, `{"path":"a.txt"}`)),
		llmtest.TextReply("the file says hi"),
	)
}

// setupWith also points HOME and XDG_STATE_HOME at empty directories so the real
// ~/.agents, session directory and stored profile are never touched, and unsets a pinned profile.
func setupWith(t *testing.T, script ...llmtest.Handler) (srv *llmtest.Server, cwd, configHome string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv(config.EnvProfile, "")
	srv = llmtest.New(t, script...)
	configHome = t.TempDir()
	cfg := fmt.Sprintf("default_model: fake/model\nproviders:\n  fake:\n    base_url: %s\nguard:\n  command: /usr/bin/false\n", srv.URL)
	if err := os.MkdirAll(filepath.Join(configHome, "agent-cli"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configHome, "agent-cli", "config.yaml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	cwd = t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "a.txt"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return srv, cwd, configHome
}

func assertEvents(t *testing.T, stdout []byte) {
	t.Helper()
	var got []agent.EventKind
	sc := bufio.NewScanner(bytes.NewReader(stdout))
	for sc.Scan() {
		var ev agent.Event
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
			t.Fatalf("non-JSON line %q: %v", sc.Text(), err)
		}
		got = append(got, ev.Kind)
	}
	if fmt.Sprint(got) != fmt.Sprint(wantEvents) {
		t.Fatalf("events %v\nwant %v", got, wantEvents)
	}
}

// writeAgents writes agent files into the project directory.
func writeAgents(t *testing.T, cwd string, files map[string]string) {
	t.Helper()
	dir := filepath.Join(cwd, ".agents", "agents")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func buildBinary(t *testing.T) string {
	t.Helper()
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go toolchain not on PATH")
	}
	bin := filepath.Join(t.TempDir(), "agent-cli")
	if out, err := exec.Command(goBin, "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	return bin
}
