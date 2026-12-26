package claudecode

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/claudecodetest"
	"github.com/agentnative-labs/agent-cli/internal/mcp"
)

// assertNoConfig fails when an MCP config file, which holds the token, is left in TMPDIR.
func assertNoConfig(t *testing.T) {
	t.Helper()
	if left, _ := filepath.Glob(filepath.Join(os.Getenv("TMPDIR"), configPattern)); len(left) > 0 {
		t.Fatalf("MCP config left behind: %v", left)
	}
}

func TestConfigRemovedWhenStartFails(t *testing.T) {
	dir := t.TempDir()
	noInit, notExecutable := filepath.Join(dir, "no-init"), filepath.Join(dir, "not-executable")
	if err := os.WriteFile(noInit, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(notExecutable, []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{noInit, notExecutable} {
		p := setup(t, claudecodetest.Script{}, echoTool)
		p.Command = command
		if _, kept, err := Run(context.Background(), p, func(Event) {}); err == nil || kept {
			t.Fatalf("%s: kept %v err %v", command, kept, err)
		}
		assertNoConfig(t)
	}
}

func TestPanickingToolDoesNotStopTheRun(t *testing.T) {
	call := func(ctx context.Context, name string, args json.RawMessage) mcp.Result {
		if name == "write" {
			panic("boom")
		}
		return echoTool(ctx, name, args)
	}
	p := setup(t, claudecodetest.Script{Turns: []claudecodetest.Turn{
		{Calls: []claudecodetest.Call{{Name: "write", Args: json.RawMessage(`{}`)}, {Name: "read", Args: json.RawMessage(`{}`)}}},
		{Text: "done"},
	}}, call)
	if text, _, err := Run(context.Background(), p, func(Event) {}); err != nil || text != "done" {
		t.Fatalf("%q %v", text, err)
	}
	if res := record(t, p).Results; len(res) != 2 || res[0] != "error: tool write panicked: boom" || res[1] != "read:{}" {
		t.Fatalf("results %q", res)
	}
}

func TestPathLeavesOutDirectoryWithWhitespace(t *testing.T) {
	for bin, want := range map[string]string{
		"/opt/claude/bin/claude":       "PATH=/opt/claude/bin:" + basePath,
		"/opt/my apps/claude":          "PATH=" + basePath,
		"/opt/tab\tdir/claude":         "PATH=" + basePath,
		"/Users/me/Claude Code/claude": "PATH=" + basePath,
	} {
		if env := environment(bin); env[0] != want {
			t.Errorf("%q: %s, want %s", bin, env[0], want)
		}
	}
}

func TestToolUseBeforeMessageStart(t *testing.T) {
	var c collector
	p := newParser(context.Background(), c.sink, func() {})
	for _, l := range []string{
		`{"type":"stream_event","event":{"type":"content_block_start","content_block":{"type":"tool_use","id":"t1"}}}`,
		`{"type":"stream_event","event":{"type":"message_stop"}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1"}]}}`,
	} {
		if err := p.handle([]byte(l)); err != nil {
			t.Fatal(err)
		}
	}
	if n := c.count(EventWaiting); n != 1 {
		t.Fatalf("%d waiting events", n)
	}
}
