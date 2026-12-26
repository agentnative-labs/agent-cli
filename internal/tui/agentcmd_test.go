package tui

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/session"
)

const (
	// The YAML escape puts a real ESC into the description.
	reviewerFile = "---\ndescription: \"reviews\\u001b[31m code\"\ntools: read\n---\nreviewer prompt"
	writerFile   = "---\ndescription: writes\ntools: read\n---\nwriter prompt"
	brokenFile   = "---\ndescription: broken\nmodel: nowhere/none\ntools: read\n---\nbroken prompt"
)

// agentHarness is a profile harness whose project level holds reviewer, writer and a broken agent.
func agentHarness(t *testing.T, script ...llmtest.Handler) (*harness, *agent.Loader) {
	t.Helper()
	h, l := profileHarness(t, script...)
	dir := filepath.Join(l.Cwd, ".agents", "agents")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"reviewer": reviewerFile, "writer": writerFile, "broken": brokenFile} {
		if err := os.WriteFile(filepath.Join(dir, name+".md"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return h, l
}

func TestAgentCommandListsUsableAgents(t *testing.T) {
	h, _ := agentHarness(t)
	h.submit(commandAgent)
	text := strings.Join(h.printed, "\n")
	shown := strings.Join(plainAll(h.printed), "\n")
	for _, line := range []string{"* default", "  reviewer  reviews[31m code", "  writer  writes"} {
		if !strings.Contains(shown, line) {
			t.Fatalf("listing %q lacks %q", shown, line)
		}
	}
	if strings.Contains(shown, "broken") || strings.Contains(text, "reviews\x1b[31m") {
		t.Fatalf("listing shows a broken agent or an escape: %q", h.printed)
	}
	if first, second, third := strings.Index(shown, "default"), strings.Index(shown, "reviewer"), strings.Index(shown, "writer"); first > second || second > third {
		t.Fatalf("listing not sorted: %q", shown)
	}
}

func TestAgentCommandSwitchesForNextTurn(t *testing.T) {
	h, _ := agentHarness(t, llmtest.TextReply("one"), llmtest.TextReply("two"))
	h.submit("first")
	h.until("first turn", h.idle)
	kept := len(h.m.params.Conversation.Messages)
	h.submit(commandAgent + " reviewer")
	h.wantPrinted("agent: reviewer")
	if h.m.running || h.m.params.Definition.Name != "reviewer" || len(h.m.params.Conversation.Messages) != kept {
		t.Fatalf("state: running %v agent %q messages %d", h.m.running, h.m.params.Definition.Name, len(h.m.params.Conversation.Messages))
	}
	if got := viewLines(h)[3]; !strings.HasPrefix(got, "  reviewer") {
		t.Fatalf("info line %q", got)
	}
	h.submit("second")
	h.until("second turn", h.idle)
	reqs := h.srv.Requests()
	if len(reqs) != 2 || !strings.Contains(reqs[1].Messages[0].Content, "reviewer prompt") || len(reqs[1].Tools) != 2 {
		t.Fatalf("second request %+v", reqs[len(reqs)-1])
	}
	if len(reqs[1].Messages) < 4 {
		t.Fatalf("conversation not kept: %+v", reqs[1].Messages)
	}
}

func TestAgentCommandRejectsAndKeeps(t *testing.T) {
	h, _ := agentHarness(t)
	h.submit(commandAgent + " nobody")
	h.wantPrinted(warningPrefix + `agent "nobody" not found; available: default, reviewer, writer`)
	h.submit(commandAgent + " broken")
	if !strings.Contains(strings.Join(plainAll(h.printed), "\n"), warningPrefix+"agent broken: ") {
		t.Fatalf("no broken agent notice: %q", h.printed)
	}
	h.submit(commandAgent + " " + agent.DefaultName)
	h.wantPrinted("agent default is already the primary agent; nothing changed")
	if h.m.params.Definition.Name != agent.DefaultName {
		t.Fatalf("agent changed to %q", h.m.params.Definition.Name)
	}
}

func TestAgentCommandNeedsExactlyOneName(t *testing.T) {
	for text, name := range map[string]string{commandAgent: "", commandAgent + "  x ": "x"} {
		if got, ok := agentArg(strings.TrimSpace(text)); !ok || got != name {
			t.Fatalf("agentArg(%q) = %q, %v", text, got, ok)
		}
	}
	for _, text := range []string{commandAgent + "x", commandAgent + " a b", commandAgent + " x\ty"} {
		if _, ok := agentArg(text); ok {
			t.Fatalf("%q is a command", text)
		}
	}
}

func TestAgentCommandIgnoredWhileRunning(t *testing.T) {
	h, _ := agentHarness(t)
	h.m.running, h.m.cancel = true, func() {}
	printed := len(h.printed)
	h.submit(commandAgent + " reviewer")
	if h.m.params.Definition.Name != agent.DefaultName || len(h.printed) != printed || h.m.input.Value() != commandAgent+" reviewer" {
		t.Fatalf("a running turn accepted /agent: agent %q input %q", h.m.params.Definition.Name, h.m.input.Value())
	}
}

func TestAgentCommandModelPinned(t *testing.T) {
	h, _ := agentHarness(t)
	h.m.params.Model = "fake/model-b"
	h.submit(commandAgent + " writer")
	h.wantPrinted("agent: writer" + agentModelPinned)
}

func TestAgentCommandPersistsInSession(t *testing.T) {
	h, _ := agentHarness(t, llmtest.TextReply("ok"))
	rec := &session.Recorder{Store: session.Store{Dir: filepath.Join(t.TempDir(), "sessions")}, Session: session.New("/p", agent.DefaultName, time.Unix(0, 0)), Now: func() time.Time { return time.Unix(1, 0) }}
	h.m.recorder = rec
	h.submit(commandAgent + " writer")
	h.submit("go")
	h.until("the turn", h.idle)
	got, err := rec.Store.Load(rec.Session.ID)
	if err != nil || got.Agent != "writer" {
		t.Fatalf("stored session %+v: %v", got, err)
	}
	h.submit(commandClear)
	if rec.Session.Agent != "writer" || h.m.params.Definition.Name != "writer" {
		t.Fatalf("after /clear: session agent %q, primary %q", rec.Session.Agent, h.m.params.Definition.Name)
	}
}

func TestAgentCommandKeepsLoaderWarnings(t *testing.T) {
	h, l := agentHarness(t)
	h.submit(commandAgent)
	h.submit(commandAgent + " reviewer")
	h.wantPrinted("agent: reviewer")
	_, warnings, err := l.Load()
	if err != nil || !slices.ContainsFunc(warnings, func(w string) bool { return strings.HasPrefix(w, "agent broken: ") }) {
		t.Fatalf("the next load lost the warning: %q, %v", warnings, err)
	}
}

func TestAgentCommandConfigError(t *testing.T) {
	h, l := agentHarness(t)
	// A last good snapshot exists, which Loader.Load would fall back to.
	if _, _, err := l.Load(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(l.ConfigPath, []byte("unknown_key: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.submit(commandAgent)
	h.wantPrintedPart(warningPrefix)
	h.submit(commandAgent + " reviewer")
	if shown := strings.Join(plainAll(h.printed), "\n"); strings.Contains(shown, "reviewer") || h.m.params.Definition.Name != agent.DefaultName {
		t.Fatalf("stale catalog used: agent %q, printed %q", h.m.params.Definition.Name, shown)
	}
}

func TestAgentSwitchUpdatesInfoModel(t *testing.T) {
	h, l := agentHarness(t)
	modeled := "---\ndescription: own model\nmodel: fake/model-b\ntools: read\n---\nmodeled prompt"
	if err := os.WriteFile(filepath.Join(l.Cwd, ".agents", "agents", "modeled.md"), []byte(modeled), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := os.ReadFile(l.ConfigPath)
	if err == nil {
		err = os.WriteFile(l.ConfigPath, append(cfg, "context:\n  fake/model-b: 1000\n"...), 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
	usage := &llm.Usage{PromptTokens: 100, CompletionTokens: 50}
	h.m.reducer.meter.Model, h.m.reducer.meter.Window, h.m.reducer.meter.Usage = "old/model", 9999, usage
	h.submit(commandAgent + " modeled")
	if got := h.m.reducer.meter; got.Model != "fake/model-b" || got.Window != 1000 || got.Usage != usage {
		t.Fatalf("meter %+v", got)
	}
	if info := viewLines(h)[3]; !strings.Contains(info, "modeled"+separator+"fake/model-b") || strings.Contains(info, "old/model") {
		t.Fatalf("info line %q", info)
	}
	h.m.params.Model = "fake/model-a"
	h.submit(commandAgent + " reviewer")
	if got := h.m.reducer.meter; got.Model != "fake/model-a" || got.Window != 0 {
		t.Fatalf("pinned meter %+v", got)
	}
	// A pinned reference that no longer resolves leaves no model rather than the old one.
	h.m.params.Model = "nowhere/none"
	h.submit(commandAgent + " writer")
	if got := h.m.reducer.meter.Model; got != "" {
		t.Fatalf("unresolved model shown as %q", got)
	}
}

func TestHelpListsAgent(t *testing.T) {
	h := newHarness(t)
	h.submit(commandHelp)
	if !strings.Contains(strings.Join(h.printed, "\n"), commandAgent+helpAgentArg) {
		t.Fatalf("help lacks %s: %q", commandAgent, h.printed)
	}
}
