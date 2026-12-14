package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/semiherdogan/agent-cli/internal/claudecodetest"
	"github.com/semiherdogan/agent-cli/internal/config"
	"github.com/semiherdogan/agent-cli/internal/guard"
	"github.com/semiherdogan/agent-cli/internal/llmtest"
	"github.com/semiherdogan/agent-cli/internal/tool"
)

const bridgedModel = "cc-model"

func TestMain(m *testing.M) {
	claudecodetest.Main()
	os.Exit(m.Run())
}

// bridgeConfig adds a claude-code provider running the fake to the harness's fake
// OpenAI provider; extra is added to the claude provider entry.
func bridgeConfig(t *testing.T, h *harness, defaultModel, extra string) *config.Config {
	t.Helper()
	cfg, err := config.Parse(fmt.Appendf(nil, `default_model: %s
providers:
  fake:
    base_url: %s
  claude:
    type: claude-code
    command: %s
%smodels:
  small: fake/model-small
  cc: claude/cc-alias
limits:
  max_steps: 10
`, defaultModel, h.srv.URL, claudecodetest.Install(t), extra))
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

// newBridgeHarness runs tester, with read, write, bash and probe, on the bridged provider.
func newBridgeHarness(t *testing.T, extra string) *harness {
	t.Helper()
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	h := newHarness(t, 10)
	h.params.Config = bridgeConfig(t, h, "claude/"+bridgedModel, extra)
	h.params.Definition.Tools = []string{tool.ReadName, tool.WriteName, tool.BashName, probeName}
	return h
}

func script(turns ...claudecodetest.Turn) string {
	return claudecodetest.Prompt(claudecodetest.Script{Turns: turns})
}

func ccCall(name string, args any) claudecodetest.Call {
	data, _ := json.Marshal(args)
	return claudecodetest.Call{Name: name, Args: data}
}

func delegate(agentName, prompt string) claudecodetest.Call {
	return ccCall(tool.AgentName, map[string]string{tool.ArgAgent: agentName, tool.ArgPrompt: prompt})
}

func recordsFor(t *testing.T, h *harness, model string) []claudecodetest.Record {
	t.Helper()
	var out []claudecodetest.Record
	for _, r := range claudecodetest.Records(t, h.dir) {
		if r.Flag("--model") == model {
			out = append(out, r)
		}
	}
	return out
}

func TestBridgedRunUsesAgentTools(t *testing.T) {
	h := newBridgeHarness(t, "")
	dir := t.TempDir()
	log, guardScript := filepath.Join(dir, "guard.log"), filepath.Join(dir, "guard.sh")
	if err := os.WriteFile(guardScript, []byte("#!/bin/sh\ncat >> '"+log+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.dir, "a.txt"), []byte("alpha\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.params.Tools = tool.NewRegistry(tool.Read{Cwd: h.dir}, tool.Write{Cwd: h.dir}, h.probe,
		tool.Bash{Cwd: h.dir, Guard: guard.Guard{Command: guardScript, Timeout: 5 * time.Second}, Timeout: 5 * time.Second, MaxTimeout: 5 * time.Second})
	h.params.Prompt = script(
		claudecodetest.Turn{Parallel: true, Calls: []claudecodetest.Call{ccCall(tool.BashName, map[string]string{"command": "echo hi"}), ccCall(tool.ReadName, map[string]string{"path": "a.txt"})}},
		claudecodetest.Turn{Text: "done"},
	)
	text, err := h.run(context.Background())
	if err != nil || text != "done" {
		t.Fatalf("%q %v", text, err)
	}
	if data, _ := os.ReadFile(log); !strings.Contains(string(data), `"agent":"tester"`) {
		t.Fatalf("guard input %q", data)
	}
	rec := recordsFor(t, h, bridgedModel)[0]
	results := strings.Join(rec.Results, "|")
	if !strings.Contains(results, "hi") || !strings.Contains(results, "alpha") {
		t.Fatalf("results %q", results)
	}
	if sys := rec.Flag("--append-system-prompt"); !strings.HasPrefix(sys, "test prompt") || !strings.Contains(sys, h.dir) {
		t.Fatalf("system prompt %q", sys)
	}
	hints := map[string]bool{}
	for _, raw := range rec.Tools {
		var tl struct {
			Name        string
			Annotations struct{ ReadOnlyHint bool }
		}
		_ = json.Unmarshal(raw, &tl)
		hints[tl.Name] = tl.Annotations.ReadOnlyHint
	}
	if len(hints) != 4 || !hints[tool.ReadName] || !hints[tool.BashName] || hints[tool.WriteName] || hints[probeName] {
		t.Fatalf("tools %v", hints)
	}
	started := map[string]string{}
	waiting := 0
	for _, ev := range h.eventsCopy() {
		switch ev.Kind {
		case EventToolStarted:
			started[ev.CallID] = ev.Tool
		case EventToolFinished:
			if started[ev.CallID] != ev.Tool || ev.DurationMS == nil || ev.IsError {
				t.Fatalf("finished %+v, started %v", ev, started)
			}
		case EventWaiting:
			waiting++
		}
	}
	if tools := slices.Sorted(func(yield func(string) bool) {
		for _, v := range started {
			yield(v)
		}
	}); !slices.Equal(tools, []string{tool.BashName, tool.ReadName}) || waiting != 2 {
		t.Fatalf("tools %v waiting %d", tools, waiting)
	}
	kinds := h.kinds()
	if kinds[0] != EventRunStarted || kinds[len(kinds)-1] != EventRunFinished || !slices.Contains(kinds, EventUsage) {
		t.Fatalf("events %v", kinds)
	}
}

// newBridgedParent makes the bridged tester the parent of the given definitions.
func newBridgedParent(t *testing.T, defs ...Definition) *harness {
	t.Helper()
	h := newBridgeHarness(t, "")
	h.params.Definition.Callable = nil
	cat := &Catalog{Agents: map[string]Definition{}}
	for _, d := range defs {
		cat.Agents[d.Name] = d
		h.params.Definition.Callable = append(h.params.Definition.Callable, d.Name)
	}
	cat.Agents[h.params.Definition.Name] = h.params.Definition
	h.params.Catalog = cat
	return h
}

func bridgedSub(name, model string, callable ...string) Definition {
	d := sub(name, model, callable...)
	d.Model = "claude/" + model
	return d
}

func TestBridgedDelegation(t *testing.T) {
	h := newBridgedParent(t, sub("alpha", "model-a"), bridgedSub("beta", "model-b"))
	h.srv.Route(llmtest.ByModel("model-a"), llmtest.TextReply("from alpha"))
	h.params.Prompt = script(
		claudecodetest.Turn{Parallel: true, Calls: []claudecodetest.Call{delegate("alpha", "task A"), delegate("beta", script(claudecodetest.Turn{Text: "from beta"}))}},
		claudecodetest.Turn{Text: "done"},
	)
	if text, err := h.run(context.Background()); err != nil || text != "done" {
		t.Fatalf("%q %v", text, err)
	}
	results := recordsFor(t, h, bridgedModel)[0].Results
	slices.Sort(results)
	if !slices.Equal(results, []string{"from alpha", "from beta"}) {
		t.Fatalf("results %q", results)
	}
	parentID, subs := "", map[string]bool{}
	for _, ev := range h.eventsCopy() {
		if ev.Agent == "tester" && parentID == "" {
			parentID = ev.RunID
		}
		if ev.Kind == EventRunFinished && ev.ParentRunID == parentID && ev.ParentRunID != "" {
			subs[ev.Agent] = true
		}
	}
	if !subs["alpha"] || !subs["beta"] {
		t.Fatalf("subagent runs %v", subs)
	}
}

func TestBridgedSubagentCap(t *testing.T) {
	h := newBridgedParent(t, sub("alpha", "model-a"))
	var active, peak atomic.Int32
	slow := func(w http.ResponseWriter, r *http.Request) {
		n := active.Add(1)
		for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
		}
		time.Sleep(150 * time.Millisecond)
		active.Add(-1)
		llmtest.TextReply("ok")(w, r)
	}
	var calls []claudecodetest.Call
	for i := range 2 * maxBridgedSubagents {
		h.srv.Route(llmtest.ByLastMessage(fmt.Sprint("task ", i)), slow)
		calls = append(calls, delegate("alpha", fmt.Sprint("task ", i)))
	}
	h.params.Prompt = script(claudecodetest.Turn{Parallel: true, Calls: calls}, claudecodetest.Turn{Text: "done"})
	if _, err := h.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if peak.Load() != maxBridgedSubagents || len(requestsFor(h, "model-a")) != len(calls) {
		t.Fatalf("peak %d, requests %d", peak.Load(), len(requestsFor(h, "model-a")))
	}
}

func TestBridgedDepthLimit(t *testing.T) {
	h := newBridgedParent(t, bridgedSub("two", "model-2", "three"), bridgedSub("three", "model-3", "two"))
	three := script(claudecodetest.Turn{Calls: []claudecodetest.Call{delegate("two", "too deep")}}, claudecodetest.Turn{Text: "three done"})
	two := script(claudecodetest.Turn{Calls: []claudecodetest.Call{delegate("three", three)}}, claudecodetest.Turn{Text: "two done"})
	h.params.Prompt = script(claudecodetest.Turn{Calls: []claudecodetest.Call{delegate("two", two)}}, claudecodetest.Turn{Text: "done"})
	if _, err := h.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := len(recordsFor(t, h, "model-2")); n != 1 {
		t.Fatalf("model-2 ran %d times", n)
	}
	rec := recordsFor(t, h, "model-3")[0]
	if strings.Contains(fmt.Sprint(rec.Tools), `"name":"agent"`) || !strings.Contains(rec.Results[0], "not available") {
		t.Fatalf("third run tools %s results %q", rec.Tools, rec.Results)
	}
}

func TestBridgedModelOverrides(t *testing.T) {
	h := newBridgeHarness(t, "")
	h.params.Definition.Model = "fake/model-x"
	h.params.Model = "claude/override"
	h.params.Prompt = script(claudecodetest.Turn{Text: "flag"})
	if text, err := h.run(context.Background()); err != nil || text != "flag" || len(recordsFor(t, h, "override")) != 1 {
		t.Fatalf("--model: %q %v", text, err)
	}

	p := newSubHarness(t, []string{"alpha"}, sub("alpha", "model-a"))
	p.dir = h.dir
	p.params.Cwd = h.dir
	p.params.Config = bridgeConfig(t, p, "fake/model-x", "")
	p.srv.Enqueue(llmtest.ToolReply(agentCall("c1", "alpha", script(claudecodetest.Turn{Text: "bridged alpha"}), "cc")), llmtest.TextReply("done"))
	if _, err := p.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if msgs := toolMessages(t, requestsFor(p, "model-x")[1]); msgs[0].Content != "bridged alpha" || len(recordsFor(t, h, "cc-alias")) != 1 {
		t.Fatalf("per-call override: %+v", msgs)
	}
}

func TestBridgedRunChecks(t *testing.T) {
	cases := []struct {
		name, extra, effort string
		script              claudecodetest.Script
		check               func(*testing.T, *harness, error)
	}{
		{name: "bad effort", effort: "extreme", check: func(t *testing.T, _ *harness, err error) {
			if err == nil || !strings.Contains(err.Error(), "agent tester") || !strings.Contains(err.Error(), "low, medium, high, xhigh, max") {
				t.Fatalf("err %v", err)
			}
		}},
		{name: "effort and replaced prompt", effort: "xhigh", extra: "    append_system_prompt: false\n", check: func(t *testing.T, h *harness, err error) {
			rec := recordsFor(t, h, bridgedModel)[0]
			if err != nil || rec.Flag("--effort") != "xhigh" || !strings.HasPrefix(rec.Flag("--system-prompt"), "test prompt") || slices.Contains(rec.Args, "--append-system-prompt") {
				t.Fatalf("%v %q", err, rec.Args)
			}
		}},
		{name: "max turns", script: claudecodetest.Script{Result: &claudecodetest.Result{Subtype: "error_max_turns", IsError: true}}, check: func(t *testing.T, _ *harness, err error) {
			if err == nil || !strings.Contains(err.Error(), "limits.max_steps") {
				t.Fatalf("err %v", err)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newBridgeHarness(t, tc.extra)
			h.params.Definition.Effort = tc.effort
			h.params.Prompt = claudecodetest.Prompt(tc.script)
			_, err := h.run(context.Background())
			tc.check(t, h, err)
		})
	}
}

func TestReloadSwitchesProviderType(t *testing.T) {
	h := newBridgeHarness(t, "")
	path := filepath.Join(t.TempDir(), "config.yaml")
	fake := claudecodetest.Install(t)
	write := func(model string) {
		writeAtomic(t, path, fmt.Sprintf("default_model: %s\nproviders:\n  fake:\n    base_url: %s\n  claude:\n    type: claude-code\n    command: %s\n", model, h.srv.URL, fake))
	}
	h.params.Loader = &Loader{ConfigPath: path, Home: t.TempDir(), Cwd: h.dir}
	h.params.Definition = Definition{Name: DefaultName}
	h.params.Prompt = script(claudecodetest.Turn{Text: "answer"})
	write("fake/model-x")
	h.srv.Enqueue(llmtest.TextReply("openai answer"))
	if text, err := h.run(context.Background()); err != nil || text != "openai answer" {
		t.Fatalf("%q %v", text, err)
	}
	write("claude/reloaded")
	if text, err := h.run(context.Background()); err != nil || text != "answer" || len(recordsFor(t, h, "reloaded")) != 1 || len(h.srv.Requests()) != 1 {
		t.Fatalf("%q %v", text, err)
	}
}
