package claudecode

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/claudecodetest"
	"github.com/agentnative-labs/agent-cli/internal/mcp"
)

func TestMain(m *testing.M) {
	claudecodetest.Main()
	os.Exit(m.Run())
}

type collector struct {
	mu     sync.Mutex
	events []Event
}

func (c *collector) sink(ev Event) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.events = append(c.events, ev)
}

func (c *collector) count(kind EventKind) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, ev := range c.events {
		if ev.Kind == kind {
			n++
		}
	}
	return n
}

func (c *collector) texts(kind EventKind) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []string
	for _, ev := range c.events {
		if ev.Kind == kind {
			out = append(out, ev.Text)
		}
	}
	return out
}

func echoTool(_ context.Context, name string, args json.RawMessage) mcp.Result {
	return mcp.Result{Text: name + ":" + string(args)}
}

// setup isolates TMPDIR and HOME and returns params running the fake with script.
func setup(t *testing.T, script claudecodetest.Script, call mcp.Handler) Params {
	t.Helper()
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	schema := json.RawMessage(`{"type":"object"}`)
	return Params{
		Command:            claudecodetest.Install(t),
		AppendSystemPrompt: true,
		SystemPrompt:       "system text",
		Prompt:             claudecodetest.Prompt(script),
		Model:              "sonnet",
		MaxTurns:           7,
		Cwd:                t.TempDir(),
		Tools:              []mcp.Tool{{Name: "read", InputSchema: schema, ReadOnly: true}, {Name: "write", InputSchema: schema}},
		Call:               call,
	}
}

func record(t *testing.T, p Params) claudecodetest.Record {
	t.Helper()
	recs := claudecodetest.Records(t, p.Cwd)
	if len(recs) != 1 {
		t.Fatalf("%d records", len(recs))
	}
	return recs[0]
}

func TestTextOnly(t *testing.T) {
	p := setup(t, claudecodetest.Script{Version: TestedVersion, Turns: []claudecodetest.Turn{{Thinking: "hmm", Text: "hello"}}}, echoTool)
	var c collector
	text, _, err := Run(context.Background(), p, c.sink)
	if err != nil || text != "hello" {
		t.Fatalf("%q %v", text, err)
	}
	want := []EventKind{EventWaiting, EventStreamingStarted, EventReasoningDelta, EventTextDelta, EventUsage}
	var got []EventKind
	for _, ev := range c.events {
		got = append(got, ev.Kind)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("events %v, want %v", got, want)
	}
	if u := c.events[4].Usage; u.PromptTokens != 1110 || u.CompletionTokens != claudecodetest.Output || u.TotalTokens != 1160 {
		t.Fatalf("usage %+v", u)
	}
}

func TestToolCallsAndProcessContract(t *testing.T) {
	leaks := []string{"ANTHROPIC_API_KEY", "ANTHROPIC_BASE_URL", "OPENAI_API_KEY", "AGENT_CLI_UNRELATED", "EDITOR"}
	for _, name := range leaks {
		t.Setenv(name, "must-not-leak")
	}
	p := setup(t, claudecodetest.Script{Turns: []claudecodetest.Turn{
		{Calls: []claudecodetest.Call{{Name: "read", Args: json.RawMessage(`{"path":"a"}`)}, {Name: "read", Args: json.RawMessage(`{"path":"b"}`)}}, Parallel: true},
		{Text: "writing", Calls: []claudecodetest.Call{{Name: "write", Args: json.RawMessage(`{"path":"c"}`)}}, ResultsFirst: true},
		{Text: "done"},
	}}, echoTool)
	var c collector
	text, kept, err := Run(context.Background(), p, c.sink)
	if err != nil || text != "done" || !kept {
		t.Fatalf("%q %v %v", text, kept, err)
	}
	if w, u := c.count(EventWaiting), c.count(EventUsage); w != 3 || u != 3 {
		t.Fatalf("waiting %d usage %d, want 3 each", w, u)
	}
	for _, ev := range c.events {
		if ev.Kind == EventUsage && (ev.Usage.PromptTokens != 1110 || ev.Usage.CompletionTokens != claudecodetest.Output) {
			t.Fatalf("usage from assistant lines: %+v", ev.Usage)
		}
	}
	rec := record(t, p)
	slices.Sort(rec.Results)
	if want := []string{`read:{"path":"a"}`, `read:{"path":"b"}`, `write:{"path":"c"}`}; !slices.Equal(rec.Results, want) {
		t.Fatalf("results %v", rec.Results)
	}
	env := strings.Join(rec.Env, "\n")
	wantPath := "PATH=" + filepath.Dir(p.Command) + ":" + basePath
	for _, want := range []string{wantPath, "MCP_TOOL_TIMEOUT=7200000", "CLAUDE_CODE_MCP_TOOL_IDLE_TIMEOUT=7200000", "DISABLE_CLAUDE_MDS=1", "HOME="} {
		if !slices.ContainsFunc(rec.Env, func(kv string) bool { return strings.HasPrefix(kv, want) }) {
			t.Errorf("env lacks %s:\n%s", want, env)
		}
	}
	allowed := slices.Concat(inheritedEnv, disabledFeatureEnv, []string{envPath, envNoProxy, strings.ToLower(envNoProxy), envToolLimit, envToolIdle})
	for _, kv := range rec.Env {
		if name, _, _ := strings.Cut(kv, envSep); !slices.Contains(allowed, name) {
			t.Errorf("env has %s, which is not allowlisted", name)
		}
	}
	if !rec.ConfigGone {
		t.Error("the MCP config outlived the init line")
	}
	if rec.Token == "" || strings.Contains(strings.Join(rec.Args, " "), rec.Token) {
		t.Fatalf("token missing or in argv %v", rec.Args)
	}
	for flag, want := range map[string]string{flagAllowedTools: "mcp__agentcli__*", flagModel: "sonnet", flagMaxTurns: "7", flagAppendSystem: "system text", flagTools: ""} {
		if got := rec.Flag(flag); got != want {
			t.Errorf("%s = %q, want %q", flag, got, want)
		}
	}
	if slices.Contains(rec.Args, flagSystemPrompt) || slices.Contains(rec.Args, flagEffort) {
		t.Errorf("unexpected flags %v", rec.Args)
	}
	cfgPath := rec.Flag(flagMCPConfig)
	if _, err := os.Stat(cfgPath); !errors.Is(err, os.ErrNotExist) || !strings.HasPrefix(cfgPath, os.Getenv("TMPDIR")) {
		t.Fatalf("config %s not removed: %v", cfgPath, err)
	}
}

func TestResultMapping(t *testing.T) {
	cases := []struct {
		name   string
		script claudecodetest.Script
		check  func(error) bool
	}{
		{"mcp failed", claudecodetest.Script{MCPStatus: "failed", Turns: []claudecodetest.Turn{{Text: "no tools"}}}, func(err error) bool {
			return err != nil && strings.Contains(err.Error(), "status failed")
		}},
		{"error result", claudecodetest.Script{Result: &claudecodetest.Result{Subtype: "error_during_execution", IsError: true, Text: "boom"}}, func(err error) bool {
			return err != nil && strings.Contains(err.Error(), "boom")
		}},
		{"not logged in", claudecodetest.Script{Result: &claudecodetest.Result{Subtype: "success", IsError: true, Text: "Not logged in · Please run /login"}}, func(err error) bool {
			return errors.As(err, new(NotLoggedInError))
		}},
		{"max turns", claudecodetest.Script{Result: &claudecodetest.Result{Subtype: subtypeMaxTurns, IsError: true}}, func(err error) bool {
			return errors.Is(err, ErrMaxTurns)
		}},
		{"crash", claudecodetest.Script{NoResult: true, Stderr: "fatal: something broke", ExitCode: 3}, func(err error) bool {
			return err != nil && strings.Contains(err.Error(), "something broke") && strings.Contains(err.Error(), "exit status 3")
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := setup(t, tc.script, echoTool)
			if _, _, err := Run(context.Background(), p, func(Event) {}); !tc.check(err) {
				t.Fatalf("err %v", err)
			}
			assertNoConfig(t)
		})
	}
}

func TestWarningsAndLongLine(t *testing.T) {
	const long = 4 << 20
	p := setup(t, claudecodetest.Script{Version: "2.0.9", RateLimit: "allowed_warning", LongLine: long, Turns: []claudecodetest.Turn{{Text: "ok"}}}, echoTool)
	var c collector
	if _, _, err := Run(context.Background(), p, c.sink); err != nil {
		t.Fatal(err)
	}
	warnings, limits := c.texts(EventWarning), c.texts(EventRateLimit)
	if len(warnings) != 1 || !strings.Contains(warnings[0], "2.0.9") || len(limits) != 1 || !strings.Contains(limits[0], "allowed_warning") {
		t.Fatalf("warnings %q, rate limits %q", warnings, limits)
	}
	deltas := c.texts(EventTextDelta)
	if len(deltas) != 2 || len(deltas[0]) != long {
		t.Fatalf("long line lost: %d deltas", len(deltas))
	}
	if !olderVersion("2.1.9", TestedVersion) || olderVersion("2.1.353", TestedVersion) || olderVersion("2.2.0", TestedVersion) || olderVersion("3", TestedVersion) {
		t.Fatal("version comparison")
	}
}

func TestCancelWhileToolRuns(t *testing.T) {
	started := make(chan struct{})
	var stopped time.Time
	slow := func(ctx context.Context, _ string, _ json.RawMessage) mcp.Result {
		close(started)
		<-ctx.Done()
		time.Sleep(200 * time.Millisecond)
		stopped = time.Now()
		return mcp.Result{Text: "stopped", IsError: true}
	}
	p := setup(t, claudecodetest.Script{Turns: []claudecodetest.Turn{{Calls: []claudecodetest.Call{{Name: "read", Args: json.RawMessage(`{}`)}}}, {Text: "never"}}}, slow)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-started
		cancel()
	}()
	_, kept, err := Run(ctx, p, func(Event) {})
	returned := time.Now()
	if !errors.Is(err, context.Canceled) || !kept {
		t.Fatalf("kept %v err %v", kept, err)
	}
	if stopped.IsZero() || returned.Before(stopped) {
		t.Fatal("Run returned before the tool stopped")
	}
	rec := record(t, p)
	if err := syscall.Kill(rec.PID, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("fake process %d still exists: %v", rec.PID, err)
	}
	if rec.Done {
		t.Fatal("fake finished its script")
	}
}

func TestSessionFlags(t *testing.T) {
	p := setup(t, claudecodetest.Script{Turns: []claudecodetest.Turn{{Text: "ok"}}}, echoTool)
	p.SessionID = "11111111-2222-4333-8444-555555555555"
	if _, _, err := Run(context.Background(), p, func(Event) {}); err != nil {
		t.Fatal(err)
	}
	if rec := record(t, p); rec.Flag(flagSessionID) != p.SessionID || rec.Flag(flagPromptSnapshot) != snapshotOff || slices.Contains(rec.Args, flagNoSessionPersist) {
		t.Fatalf("args %q", rec.Args)
	}
	p.SessionID, p.Resume, p.Cwd = "", "99999999-2222-4333-8444-555555555555", t.TempDir()
	var c collector
	_, kept, err := Run(context.Background(), p, c.sink)
	if kept || !errors.Is(err, ErrSessionNotFound) || !strings.Contains(err.Error(), "No conversation found with session ID: "+p.Resume) || c.count(EventWaiting) != 0 {
		t.Fatalf("unknown session: %v, %d waiting", err, c.count(EventWaiting))
	}
}

func TestProxyEnvironmentSkipsLoopback(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://proxy.example:3128")
	t.Setenv("https_proxy", "http://proxy.example:3128")
	t.Setenv("NO_PROXY", "corp.example")
	t.Setenv("no_proxy", "")
	env := environment("/bin/claude")
	for _, want := range []string{"https_proxy=http://proxy.example:3128", "NO_PROXY=corp.example,127.0.0.1,localhost", "no_proxy=127.0.0.1,localhost"} {
		if !slices.Contains(env, want) {
			t.Errorf("env lacks %s: %q", want, env)
		}
	}
}

func TestNoWaitingAfterCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var c collector
	p := newParser(ctx, c.sink, func() {})
	lines := []string{
		`{"type":"system","subtype":"init","mcp_servers":[{"name":"agentcli","status":"connected"}]}`,
		`{"type":"stream_event","event":{"type":"message_start","message":{"usage":{}}}}`,
		`{"type":"stream_event","event":{"type":"content_block_start","content_block":{"type":"tool_use","id":"t1"}}}`,
		`{"type":"stream_event","event":{"type":"message_stop"}}`,
	}
	for _, l := range lines {
		if err := p.handle([]byte(l)); err != nil {
			t.Fatal(err)
		}
	}
	cancel()
	_ = p.handle([]byte(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1"}]}}`))
	if n := c.count(EventWaiting); n != 1 {
		t.Fatalf("%d waiting events, want only the one before cancellation", n)
	}
}

func TestFindBinary(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", dir)
	bin := filepath.Join(dir, "claude-fake")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := findBinary("claude-fake"); err != nil || got != bin {
		t.Fatalf("%q %v", got, err)
	}
	_, err := findBinary("claude-missing-x")
	if err == nil || !strings.Contains(err.Error(), "command key") || !strings.Contains(err.Error(), ".local/bin") {
		t.Fatalf("err %v", err)
	}
	p := setup(t, claudecodetest.Script{}, echoTool)
	p.Command = "claude-missing-x"
	if _, _, err := Run(context.Background(), p, func(Event) {}); err == nil {
		t.Fatal("missing binary ran")
	}
}
