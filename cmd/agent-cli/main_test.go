package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

func TestRunJSON(t *testing.T) {
	_, cwd, home := setup(t)
	t.Setenv("XDG_CONFIG_HOME", home)
	var stdout, stderr bytes.Buffer
	if code := run([]string{cmdRun, "--json", "--cwd", cwd, "read a.txt"}, strings.NewReader(""), &stdout, &stderr); code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	assertEvents(t, stdout.Bytes())
	// The usage log legitimately creates the state directory; only sessions must stay absent.
	if _, err := os.Stat(filepath.Join(os.Getenv("XDG_STATE_HOME"), "agent-cli", "sessions")); !os.IsNotExist(err) {
		t.Fatalf("run wrote session state: %v", err)
	}
}

func TestRunTextFromStdin(t *testing.T) {
	srv, cwd, home := setup(t)
	t.Setenv("XDG_CONFIG_HOME", home)
	var stdout, stderr bytes.Buffer
	if code := run([]string{cmdRun, "--cwd", cwd}, strings.NewReader("read a.txt\n"), &stdout, &stderr); code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	if stdout.String() != "the file says hi\n" || !strings.Contains(stderr.String(), "[read] a.txt") {
		t.Fatalf("stdout %q stderr %q", stdout.String(), stderr.String())
	}
	if got := srv.Requests()[0].Messages[1].Content; got != "read a.txt" {
		t.Fatalf("prompt %q", got)
	}
}

func TestUsageVersionAndErrors(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	var stdout, stderr bytes.Buffer
	if code := run(nil, nil, &stdout, &stderr); code != exitUsage || !strings.Contains(stderr.String(), "Usage") {
		t.Fatalf("no args: %d %q", code, stderr.String())
	}
	stderr.Reset()
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = pr.Close(), pw.Close() }()
	if code := run([]string{"--agent", "x"}, pr, pw, &stderr); code != exitUsage || !strings.Contains(stderr.String(), "Usage") {
		t.Fatalf("chat without a terminal: %d %q", code, stderr.String())
	}
	stdout.Reset()
	if code := run([]string{cmdVersion}, nil, &stdout, &stderr); code != exitOK || stdout.String() != version+"\n" {
		t.Fatalf("version: %d %q", code, stdout.String())
	}
	stderr.Reset()
	if code := run([]string{cmdRun, "hi"}, nil, &stdout, &stderr); code != exitError || !strings.Contains(stderr.String(), "config file not found") {
		t.Fatalf("missing config: %d %q", code, stderr.String())
	}
}

func TestRunAgentFlag(t *testing.T) {
	srv, cwd, home := setupWith(t, llmtest.TextReply("helped"))
	t.Setenv("XDG_CONFIG_HOME", home)
	writeAgents(t, cwd, map[string]string{"helper.md": helperAgent, "broken.md": "---\ntools: [teleport]\n---\nx"})
	var stdout, stderr bytes.Buffer
	if code := run([]string{cmdRun, "--agent", "helper", "--cwd", cwd, "hi"}, nil, &stdout, &stderr); code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	req := srv.Requests()[0]
	if req.Model != "model-h" || !strings.HasPrefix(req.Messages[0].Content, "helper prompt") || len(req.Tools) != 2 {
		t.Fatalf("request %+v", req)
	}
	if strings.Count(stderr.String(), "warning:") != 1 || !strings.Contains(stderr.String(), `"teleport"`) {
		t.Fatalf("stderr %q", stderr.String())
	}

	stderr.Reset()
	if code := run([]string{cmdRun, "--agent", "nope", "--cwd", cwd, "hi"}, nil, &stdout, &stderr); code != exitError ||
		!strings.Contains(stderr.String(), `agent "nope" not found`) || !strings.Contains(stderr.String(), "available: default, helper") {
		t.Fatalf("unknown agent: %d %q", code, stderr.String())
	}
}

func TestRunTextSummarisesAgentCall(t *testing.T) {
	_, cwd, home := setupWith(t,
		llmtest.ToolReply(llmtest.Call("c1", tool.AgentName, `{"agent":"helper","prompt":"look at a.txt\nthen report"}`)),
		llmtest.TextReply("helped"),
		llmtest.TextReply("done"),
	)
	t.Setenv("XDG_CONFIG_HOME", home)
	writeAgents(t, cwd, map[string]string{"helper.md": helperAgent})
	var stdout, stderr bytes.Buffer
	if code := run([]string{cmdRun, "--cwd", cwd, "delegate"}, nil, &stdout, &stderr); code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	if want := "[agent] helper: look at a.txt "; !strings.Contains(stderr.String(), want) {
		t.Fatalf("stderr %q lacks %q", stderr.String(), want)
	}
}

func TestAgentsCommand(t *testing.T) {
	_, cwd, home := setupWith(t)
	t.Setenv("XDG_CONFIG_HOME", home)
	writeAgents(t, cwd, map[string]string{"helper.md": helperAgent, "default.md": "---\n---\nhijack", "quiet.md": "---\ncatalog: false\n---\nq"})
	skillDir := filepath.Join(cwd, ".agents", "skills", "notes")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: notes\ndescription: take notes\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := run([]string{cmdAgents, "--cwd", cwd}, nil, &stdout, &stderr); code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	out := stdout.String()
	if strings.Count(out, "catalog: off") != 1 {
		t.Errorf("want one catalog: off line:\n%s", out)
	}
	for _, want := range []string{
		"default (embedded)", "tools: read, write, edit, bash, outline, agent", "subagents: helper",
		"helper (project)", "model: fake/model-h", "tools: read, outline\n",
		"notes (project)", "default.md ignored, embedded definition wins",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
}

// TestBinarySmoke builds the real binary and runs it against the fake server.
func TestBinarySmoke(t *testing.T) {
	bin := buildBinary(t)
	_, cwd, home := setup(t)
	cmd := exec.Command(bin, cmdRun, "--json", "--cwd", cwd, "read a.txt")
	cmd.Env = append(os.Environ(), "XDG_CONFIG_HOME="+home)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v: %s", err, stderr.String())
	}
	assertEvents(t, stdout)
}

// TestBinarySIGHUP closes the "terminal" of a run whose bash command sleeps: the
// binary must exit and take the command, which runs in its own session, with it.
func TestBinarySIGHUP(t *testing.T) {
	bin := buildBinary(t)
	srv, cwd, home := setupWith(t, llmtest.ToolReply(llmtest.Call("c1", tool.BashName, `{"command":"echo $$ > pid; exec sleep 60"}`)))
	cfg := fmt.Sprintf("default_model: fake/model\nproviders:\n  fake:\n    base_url: %s\nguard:\n  command: /usr/bin/true\n", srv.URL)
	if err := os.WriteFile(filepath.Join(home, "agent-cli", "config.yaml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, cmdRun, "--cwd", cwd, "sleep")
	cmd.Env = append(os.Environ(), "XDG_CONFIG_HOME="+home)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	pid := waitPid(t, filepath.Join(cwd, "pid"))
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	if err := cmd.Process.Signal(syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	select {
	case <-exited:
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("agent-cli did not exit on SIGHUP")
	}
	if err := syscall.Kill(pid, 0); err == nil {
		t.Fatalf("sleep %d outlived agent-cli", pid)
	}
}

// waitPid waits for the shell to write its pid, which it does just before exec.
func waitPid(t *testing.T, path string) int {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		data, err := os.ReadFile(path)
		if pid, convErr := strconv.Atoi(strings.TrimSpace(string(data))); err == nil && convErr == nil {
			return pid
		}
	}
	t.Fatal("the command never started")
	return 0
}

// TestBinaryDelegation runs the binary with the embedded default agent delegating to a project agent.
func TestBinaryDelegation(t *testing.T) {
	bin := buildBinary(t)
	call := llmtest.Call("c1", tool.AgentName, `{"agent":"helper","prompt":"what is in a.txt?"}`)
	srv, cwd, home := setupWith(t, llmtest.ToolReply(call), llmtest.TextReply("helper says hi"))
	srv.Route(llmtest.ByModel("model-h"), llmtest.TextReply("a.txt says hi"))
	writeAgents(t, cwd, map[string]string{"helper.md": helperAgent})
	cmd := exec.Command(bin, cmdRun, "--json", "--cwd", cwd, "ask the helper")
	cmd.Env = append(os.Environ(), "XDG_CONFIG_HOME="+home)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v: %s", err, stderr.String())
	}
	var primaryID string
	helperEvents := 0
	sc := bufio.NewScanner(bytes.NewReader(stdout))
	for sc.Scan() {
		var ev agent.Event
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
			t.Fatalf("non-JSON line %q: %v", sc.Text(), err)
		}
		switch ev.Agent {
		case agent.DefaultName:
			primaryID = ev.RunID
		case "helper":
			if ev.ParentRunID == "" || ev.ParentRunID != primaryID {
				t.Fatalf("helper event %+v, primary %s", ev, primaryID)
			}
			helperEvents++
		}
	}
	if helperEvents == 0 {
		t.Fatalf("no helper events:\n%s", stdout)
	}
	reqs := srv.Requests()
	if len(reqs) != 3 || reqs[1].Model != "model-h" || reqs[2].Messages[len(reqs[2].Messages)-1].Content != "a.txt says hi" {
		t.Fatalf("requests %+v", reqs)
	}
}
