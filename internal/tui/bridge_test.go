package tui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/semiherdogan/agent-cli/internal/claudecodetest"
	"github.com/semiherdogan/agent-cli/internal/config"
	"github.com/semiherdogan/agent-cli/internal/session"
)

func TestMain(m *testing.M) {
	claudecodetest.Main()
	os.Exit(m.Run())
}

func ccScript(turns ...claudecodetest.Turn) string {
	return claudecodetest.Prompt(claudecodetest.Script{Turns: turns})
}

// recordFor returns the fake's record of the run that received prompt.
func recordFor(t *testing.T, dir, prompt string) claudecodetest.Record {
	t.Helper()
	for _, r := range claudecodetest.Records(t, dir) {
		if r.Prompt == prompt {
			return r
		}
	}
	t.Fatalf("no run received %q", prompt)
	return claudecodetest.Record{}
}

func TestBridgedChat(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	now := func() time.Time { return newFakeClock().Now() }
	rec := &session.Recorder{Store: session.Store{Dir: filepath.Join(t.TempDir(), "sessions")}, Session: session.New("/p", testAgent, now()), Now: now}
	h := newHarnessWith(t, Options{Recorder: rec}, nil)
	cfg, err := config.Parse(fmt.Appendf(nil, "default_model: claude/cc\nproviders:\n  claude:\n    type: claude-code\n    command: %s\ncontext:\n  claude/cc: 10000\n", claudecodetest.Install(t)))
	if err != nil {
		t.Fatal(err)
	}
	h.m.params.Config = cfg
	cwd := h.m.params.Cwd

	h.submit(ccScript(claudecodetest.Turn{Calls: []claudecodetest.Call{{Name: "missing", Args: json.RawMessage(`{}`)}}}, claudecodetest.Turn{Text: "one"}))
	h.until("first turn", h.idle)
	if !strings.Contains(h.m.View().Content, "ctx 11% 1.1k/10.0k") || !slices.ContainsFunc(h.printed, func(l string) bool { return strings.Contains(l, "2 requests · 2.2k in · 100 out") }) {
		t.Fatalf("meter or summary missing; printed %q\n%s", h.printed, h.m.View().Content)
	}
	stored, err := rec.Store.Load(rec.Session.ID)
	if err != nil || stored.ClaudeCode == nil || stored.ClaudeCode.Provider != "claude" || stored.ClaudeCode.Seen != 2 {
		t.Fatalf("stored %+v %v", stored, err)
	}
	id := stored.ClaudeCode.ID

	h.submit(ccScript(claudecodetest.Turn{Calls: []claudecodetest.Call{{Name: slowName, Args: json.RawMessage(`{}`)}}}, claudecodetest.Turn{Text: "never"}))
	h.waitSlowTool()
	h.send(keyEscMsg)
	h.until("cancelled turn", h.idle)
	if stored, err = rec.Store.Load(rec.Session.ID); err != nil || len(stored.Messages) != 4 || stored.Messages[3].Content != "cancelled" || stored.ClaudeCode.ID != id {
		t.Fatalf("after cancel %+v %v", stored, err)
	}
	after := ccScript(claudecodetest.Turn{Text: "after"})
	h.submit(after)
	h.until("turn after cancel", h.idle)
	if r := recordFor(t, cwd, after); r.Flag("--resume") != id {
		t.Fatalf("turn after cancel %q", r.Args)
	}

	h.submit(commandClear)
	if h.m.params.Conversation.ClaudeCode != nil || rec.Session.ClaudeCode != nil {
		t.Fatal("/clear kept the Claude Code session")
	}
	fresh := ccScript(claudecodetest.Turn{Text: "fresh"})
	h.submit(fresh)
	h.until("turn after clear", h.idle)
	if r := recordFor(t, cwd, fresh); r.Flag("--session-id") == "" || r.Flag("--session-id") == id || slices.Contains(r.Args, "--resume") {
		t.Fatalf("turn after clear %q", r.Args)
	}
}
