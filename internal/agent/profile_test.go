package agent

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/claudecodetest"
	"github.com/agentnative-labs/agent-cli/internal/config"
	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

const profileConfig = `default_model: primary
profile: a
providers:
  fake:
    base_url: %s
%sprofiles:
  a:
    primary: %s
    worker: fake/worker-a
  b:
    primary: fake/primary-b
    worker: fake/worker-b
models:
  plain: fake/plain
`

// profileHarness runs the embedded default through a loader whose profile state lives in state.
func profileHarness(t *testing.T, h *harness, extraProviders, primaryA string) (*Loader, string) {
	t.Helper()
	t.Setenv(config.EnvProfile, "")
	path, state := filepath.Join(t.TempDir(), "config.yaml"), t.TempDir()
	writeAtomic(t, path, fmt.Sprintf(profileConfig, h.srv.URL, extraProviders, primaryA))
	l := &Loader{ConfigPath: path, StateDir: state, Home: t.TempDir(), Cwd: h.dir}
	h.params.Loader, h.params.Definition = l, Definition{Name: DefaultName}
	return l, state
}

func switchTo(t *testing.T, l *Loader, name string) {
	if err := config.SwitchProfile(l.ConfigPath, l.StateDir, name); err != nil {
		t.Error(err)
	}
}

func TestProfileSwitchBetweenTurnsAndSubagentCalls(t *testing.T) {
	h := newHarness(t, 10)
	l, _ := profileHarness(t, h, "", "fake/primary-a")
	writeAtomic(t, filepath.Join(h.dir, ".agents", "agents", implementer+".md"), "---\ndescription: implements\nmodel: worker\ntools: read\n---\nx")
	h.srv.Route(llmtest.ByModel("worker-a"), editThen(func() { switchTo(t, l, "b") }, llmtest.TextReply("old")))
	h.srv.Route(llmtest.ByModel("worker-b"), llmtest.TextReply("new"))
	h.srv.Enqueue(
		llmtest.ToolReply(agentCall("c1", implementer, "first", "")),
		llmtest.ToolReply(agentCall("c2", implementer, "second", "")),
		llmtest.TextReply("done"),
		llmtest.TextReply("next turn"),
	)
	for _, prompt := range []string{"delegate twice", "again"} {
		h.params.Prompt = prompt
		if _, err := h.run(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	var models []string
	for _, r := range h.srv.Requests() {
		models = append(models, r.Model)
	}
	if want := "[primary-a worker-a primary-a worker-b primary-a primary-b]"; fmt.Sprint(models) != want {
		t.Fatalf("models %v, want %s", models, want)
	}
	var profiles []string
	for _, ev := range h.eventsCopy() {
		if ev.Kind == EventRunStarted {
			profiles = append(profiles, ev.Profile)
		}
	}
	if fmt.Sprint(profiles) != "[a a b b]" {
		t.Fatalf("run_started profiles %v", profiles)
	}
}

func TestProfileSharedByTwoProcesses(t *testing.T) {
	h := newHarness(t, 10)
	first, state := profileHarness(t, h, "", "fake/primary-a")
	second := &Loader{ConfigPath: first.ConfigPath, StateDir: state, Cwd: h.dir}
	pinned := &Loader{ConfigPath: first.ConfigPath, StateDir: state, Cwd: h.dir, Profile: "a"}
	switchTo(t, first, "b")
	for _, l := range []*Loader{first, second, pinned} {
		if _, _, err := l.Load(); err != nil {
			t.Fatal(err)
		}
	}
	if first.last.Config.Active != "b" || second.last.Config.Active != "b" || pinned.last.Config.Active != "a" {
		t.Fatalf("active %s %s %s", first.last.Config.Active, second.last.Config.Active, pinned.last.Config.Active)
	}
	writeAtomic(t, filepath.Join(state, "profile"), "gone\n")
	var reported [][]string
	for range 2 {
		snap, warnings, err := second.Load()
		if err != nil || snap.Config.Active != "a" {
			t.Fatalf("stale state must fall back to the config default: %v", err)
		}
		reported = append(reported, warnings)
	}
	if len(reported[0]) != 1 || !strings.Contains(reported[0][0], `profile "gone" in `+filepath.Join(state, "profile")) || len(reported[1]) != 0 {
		t.Fatalf("want the stale state warning once, got %q", reported)
	}
}

func TestInvalidLocalOverlayKeepsLastGood(t *testing.T) {
	h := newHarness(t, 10)
	l, _ := profileHarness(t, h, "", "fake/primary-a")
	good, _, err := l.Load()
	if err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(filepath.Dir(l.ConfigPath), "config.local.yaml")
	writeAtomic(t, local, "profile: b\ncolour: red\n")
	var reported [][]string
	for range 2 {
		snap, warnings, err := l.Load()
		if err != nil || snap != good {
			t.Fatalf("an invalid overlay must keep the last good snapshot: %v", err)
		}
		reported = append(reported, warnings)
	}
	if len(reported[0]) != 1 || !strings.Contains(reported[0][0], "reload failed") || !strings.Contains(reported[0][0], local) || len(reported[1]) != 0 {
		t.Fatalf("want one warning naming %s, got %q", local, reported)
	}
	writeAtomic(t, local, "profile: b\n")
	if snap, _, err := l.Load(); err != nil || snap.Config.Active != "b" || snap.Config.LocalPath != local {
		t.Fatalf("fixed overlay: %v", err)
	}
}

func TestModelEnumFollowsProfile(t *testing.T) {
	h := newHarness(t, 10)
	l, _ := profileHarness(t, h, "", "fake/primary-a")
	enum := func(pin string) []string {
		l.Profile = pin
		cfg, err := l.Config()
		if err != nil {
			t.Fatal(err)
		}
		r := &run{RunParams: RunParams{Config: cfg}}
		return r.agentSchema().Properties[tool.ArgModel].Enum
	}
	if a, b := enum("a"), enum("b"); !slices.Equal(a, []string{"plain", "primary", "worker"}) || !slices.Equal(a, b) {
		t.Fatalf("enum a %v b %v", a, b)
	}
	writeAtomic(t, l.ConfigPath, strings.Replace(fmt.Sprintf(profileConfig, h.srv.URL, "", "fake/primary-a"), "    worker: fake/worker-b\n", "    worker: fake/worker-b\n    strong: fake/strong-b\n", 1))
	if a, b := enum("a"), enum("b"); !slices.Equal(a, []string{"plain", "primary", "worker"}) || !slices.Equal(b, []string{"plain", "primary", "strong", "worker"}) {
		t.Fatalf("enum a %v b %v", a, b)
	}
}

func TestAgentToolRejectsAliasOfInactiveProfile(t *testing.T) {
	h := newHarness(t, 10)
	l, _ := profileHarness(t, h, "", "fake/primary-a")
	writeAtomic(t, l.ConfigPath, strings.Replace(fmt.Sprintf(profileConfig, h.srv.URL, "", "fake/primary-a"), "    worker: fake/worker-b\n", "    worker: fake/worker-b\n    strong: fake/strong-b\n", 1))
	writeAtomic(t, filepath.Join(h.dir, ".agents", "agents", implementer+".md"), "---\ndescription: implements\nmodel: worker\ntools: read\n---\nx")
	h.srv.Enqueue(llmtest.ToolReply(agentCall("c1", implementer, "go", "strong")), llmtest.TextReply("done"))
	if _, err := h.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	reqs := h.srv.Requests()
	if len(reqs) != 2 {
		t.Fatalf("%d requests; the rejected call must not start a run", len(reqs))
	}
	if msgs := toolMessages(t, reqs[1]); len(msgs) != 1 || !strings.Contains(msgs[0].Content, `"strong"`) {
		t.Fatalf("tool messages %+v", msgs)
	}
}

// TestProfileSwitchAcrossTheBridge moves the primary from claude-code to an
// OpenAI-compatible provider and back within one conversation.
func TestProfileSwitchAcrossTheBridge(t *testing.T) {
	h := newBridgeHarness(t, "")
	claude := fmt.Sprintf("  claude:\n    type: claude-code\n    command: %s\n", claudecodetest.Install(t))
	l, _ := profileHarness(t, h, claude, "claude/"+bridgedModel)
	if _, err := chat(t, h, script(claudecodetest.Turn{Text: "claude one"})); err != nil {
		t.Fatal(err)
	}
	takeRecords(t, h)
	switchTo(t, l, "b")
	h.srv.Enqueue(llmtest.TextReply("openai two"))
	if text, err := chat(t, h, "question two"); err != nil || text != "openai two" {
		t.Fatalf("%q %v", text, err)
	}
	req := h.srv.Requests()[0]
	if req.Model != "primary-b" || !slices.ContainsFunc(req.Messages, func(m llm.Message) bool { return m.Content == "claude one" }) {
		t.Fatalf("OpenAI request after the switch %s %+v", req.Model, req.Messages)
	}
	switchTo(t, l, "a")
	if text, err := chat(t, h, script(claudecodetest.Turn{Text: "claude three"})); err != nil || text != "claude three" {
		t.Fatalf("%q %v", text, err)
	}
	rec := takeRecords(t, h)[0]
	if rec.Flag("--resume") == "" || rec.Flag("--model") != bridgedModel || !strings.Contains(rec.Prompt, transcriptOpen) ||
		!strings.Contains(rec.Prompt, "question two") || !strings.Contains(rec.Prompt, "openai two") || strings.Contains(rec.Prompt, "claude one") {
		t.Fatalf("bridged turn after switching back %q", rec.Prompt)
	}
	if msgs := h.params.Conversation.Messages; len(msgs) < 6 {
		t.Fatalf("conversation %+v", msgs)
	}
}
