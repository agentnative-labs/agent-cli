package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/claudecode"
	"github.com/agentnative-labs/agent-cli/internal/claudecodetest"
	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/mcp"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

// chat runs one interactive turn, like the TUI does.
func chat(t *testing.T, h *harness, prompt string) (string, error) {
	t.Helper()
	h.params.Prompt, h.params.Interactive = prompt, true
	return h.run(context.Background())
}

// takeRecords returns the fake's records written since the last call.
func takeRecords(t *testing.T, h *harness) []claudecodetest.Record {
	t.Helper()
	recs := claudecodetest.Records(t, h.dir)
	paths, _ := filepath.Glob(filepath.Join(h.dir, "fake-claude-*.json"))
	for _, p := range paths {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	return recs
}

func TestBridgedConversationSession(t *testing.T) {
	h := newBridgeHarness(t, "")
	if _, err := chat(t, h, script(claudecodetest.Turn{Text: "one"})); err != nil {
		t.Fatal(err)
	}
	cc := h.params.Conversation.ClaudeCode
	first := takeRecords(t, h)
	if len(first) != 1 || cc == nil || cc.Provider != "claude" || first[0].Flag("--session-id") != cc.ID || first[0].Flag("--system-prompt-snapshot") != "off" ||
		slices.Contains(first[0].Args, "--no-session-persistence") || slices.Contains(first[0].Args, "--resume") {
		t.Fatalf("first turn %+v %v", cc, first)
	}
	second := script(claudecodetest.Turn{Text: "two"})
	if text, err := chat(t, h, second); err != nil || text != "two" {
		t.Fatalf("%q %v", text, err)
	}
	rec := takeRecords(t, h)
	if len(rec) != 1 || rec[0].Flag("--resume") != cc.ID || slices.Contains(rec[0].Args, "--session-id") || rec[0].Prompt != second {
		t.Fatalf("second turn %v", rec)
	}
	msgs := h.params.Conversation.Messages
	if len(msgs) != 4 || msgs[1].Content != "one" || msgs[3].Content != "two" || msgs[2].Role != llm.RoleUser || h.params.Conversation.ClaudeCode.Seen != 4 {
		t.Fatalf("conversation %+v", msgs)
	}

	h.params.Interactive, h.params.Prompt = false, script(claudecodetest.Turn{Text: "once"})
	if _, err := h.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if args := takeRecords(t, h)[0].Args; !slices.Contains(args, "--no-session-persistence") || slices.Contains(args, "--session-id") ||
		slices.Contains(args, "--resume") || slices.Contains(args, "--system-prompt-snapshot") {
		t.Fatalf("one-shot args %q", args)
	}
}

func TestBridgedTranscript(t *testing.T) {
	h := newBridgeHarness(t, "")
	h.params.Model = "fake/model-x"
	h.srv.Enqueue(llmtest.ToolReply(probeCall("c1", "p1", 0)), llmtest.TextReply("openai one"))
	if _, err := chat(t, h, "question one"); err != nil {
		t.Fatal(err)
	}
	h.params.Model = ""
	if _, err := chat(t, h, script(claudecodetest.Turn{Text: "claude two"})); err != nil {
		t.Fatal(err)
	}
	prompt := takeRecords(t, h)[0].Prompt
	if !strings.Contains(prompt, transcriptOpen+"\n<user>\nquestion one\n</user>\n<assistant>\nopenai one\n</assistant>\n"+transcriptClose) || strings.Contains(prompt, "probe p1") {
		t.Fatalf("first bridged prompt %q", prompt)
	}

	h.params.Model = "fake/model-x"
	h.srv.Enqueue(llmtest.TextReply("openai three"))
	if _, err := chat(t, h, "question three"); err != nil {
		t.Fatal(err)
	}
	if last := h.srv.Requests()[2].Messages; !slices.ContainsFunc(last, func(m llm.Message) bool { return m.Content == "claude two" }) {
		t.Fatalf("bridged reply missing from the OpenAI history %+v", last)
	}
	h.params.Model = ""
	if _, err := chat(t, h, script(claudecodetest.Turn{Text: "claude four"})); err != nil {
		t.Fatal(err)
	}
	rec := takeRecords(t, h)[0]
	if rec.Flag("--resume") == "" || strings.Count(rec.Prompt, transcriptOpen) != 1 || !strings.Contains(rec.Prompt, "question three") ||
		!strings.Contains(rec.Prompt, "openai three") || strings.Contains(rec.Prompt, "question one") || strings.Contains(rec.Prompt, "claude two") {
		t.Fatalf("prompt after switching back %q", rec.Prompt)
	}
}

func TestBridgedResumeFallback(t *testing.T) {
	h := newBridgeHarness(t, "")
	if _, err := chat(t, h, script(claudecodetest.Turn{Text: "one"})); err != nil {
		t.Fatal(err)
	}
	old := h.params.Conversation.ClaudeCode.ID
	takeRecords(t, h)
	if err := os.Remove(claudecodetest.SessionPath(os.Getenv("HOME"), old)); err != nil {
		t.Fatal(err)
	}
	if text, err := chat(t, h, script(claudecodetest.Turn{Text: "two"})); err != nil || text != "two" {
		t.Fatalf("%q %v", text, err)
	}
	cc := h.params.Conversation.ClaudeCode
	var resumed, started []claudecodetest.Record
	for _, r := range takeRecords(t, h) {
		if r.Flag("--resume") == old {
			resumed = append(resumed, r)
		}
		if r.Flag("--session-id") == cc.ID {
			started = append(started, r)
		}
	}
	if len(resumed) != 1 || len(started) != 1 || cc.ID == old || !strings.Contains(started[0].Prompt, "<assistant>\none\n</assistant>") {
		t.Fatalf("fallback: resumed %d started %+v", len(resumed), started)
	}
	var warnings []string
	for _, ev := range h.eventsCopy() {
		if ev.Kind == EventWarning {
			warnings = append(warnings, ev.Text)
		}
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], old) {
		t.Fatalf("warnings %q", warnings)
	}

	_, err := chat(t, h, claudecodetest.Prompt(claudecodetest.Script{Result: &claudecodetest.Result{Subtype: "success", IsError: true, Text: "Not logged in · Please run /login"}}))
	msgs := h.params.Conversation.Messages
	if !errors.As(err, new(claudecode.NotLoggedInError)) || len(takeRecords(t, h)) != 1 || h.params.Conversation.ClaudeCode.ID != cc.ID ||
		!strings.HasPrefix(msgs[len(msgs)-1].Content, errorPrefix) {
		t.Fatalf("not logged in: %v %+v", err, msgs)
	}
}

func TestBridgedFailedFirstTurnLeavesNoSession(t *testing.T) {
	h := newBridgeHarness(t, "")
	_, err := chat(t, h, claudecodetest.Prompt(claudecodetest.Script{Result: &claudecodetest.Result{Subtype: "success", IsError: true, Text: "Not logged in · Please run /login"}}))
	if !errors.As(err, new(claudecode.NotLoggedInError)) || h.params.Conversation.ClaudeCode != nil || len(takeRecords(t, h)) != 1 {
		t.Fatalf("not logged in: %v %+v", err, h.params.Conversation.ClaudeCode)
	}
	if text, err := chat(t, h, script(claudecodetest.Turn{Text: "two"})); err != nil || text != "two" {
		t.Fatalf("%q %v", text, err)
	}
	rec, cc := takeRecords(t, h), h.params.Conversation.ClaudeCode
	if len(rec) != 1 || slices.Contains(rec[0].Args, "--resume") || cc == nil || rec[0].Flag("--session-id") != cc.ID || cc.Seen != 4 {
		t.Fatalf("second turn %+v %v", cc, rec)
	}
	if slices.Contains(h.kinds(), EventWarning) {
		t.Fatalf("warning after a failed first turn: %v", h.eventsCopy())
	}
}

func TestBridgedCancelledTurnResumes(t *testing.T) {
	h := newBridgeHarness(t, "")
	ctx, cancel := context.WithCancel(context.Background())
	h.probe.onStart = func(string) { cancel() }
	h.params.Prompt, h.params.Interactive = script(claudecodetest.Turn{Calls: []claudecodetest.Call{ccCall(probeName, probeArgs{ID: "p", SleepMS: 10_000})}}, claudecodetest.Turn{Text: "never"}), true
	if _, err := h.run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v", err)
	}
	id, msgs := h.params.Conversation.ClaudeCode.ID, h.params.Conversation.Messages
	if len(msgs) != 2 || msgs[1].Content != cancelledResult {
		t.Fatalf("cancelled turn %+v", msgs)
	}
	takeRecords(t, h)
	if _, err := chat(t, h, script(claudecodetest.Turn{Text: "after"})); err != nil {
		t.Fatal(err)
	}
	if rec := takeRecords(t, h); len(rec) != 1 || rec[0].Flag("--resume") != id {
		t.Fatalf("after cancel %v", rec)
	}
}

// TestBridgedCallAfterCancel covers a tools/call Claude Code sends while it is being stopped.
func TestBridgedCallAfterCancel(t *testing.T) {
	h := newBridgeHarness(t, "")
	r := &run{RunParams: h.params, allowed: map[string]bool{probeName: true, tool.BashName: true, tool.AgentName: true}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	call := r.bridgedCall(make(chan struct{}, 1))
	for _, name := range []string{probeName, tool.BashName, tool.AgentName} {
		if res := call(ctx, name, []byte(`{"id":"p","command":"sleep 5"}`)); res != (mcp.Result{Text: cancelledResult, IsError: true}) {
			t.Fatalf("%s: %+v", name, res)
		}
	}
	if len(h.probe.started) != 0 || len(h.eventsCopy()) != 0 {
		t.Fatalf("started %v events %v", h.probe.started, h.kinds())
	}
}
