package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/guard"
	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

const parentName = "parent"

// newSubHarness runs parent as the primary agent with the given definitions in the catalog.
func newSubHarness(t *testing.T, parentCallable []string, defs ...Definition) *harness {
	t.Helper()
	h := newHarness(t, 10)
	h.params.Config = testConfig(t, h.srv.URL)
	parent := Definition{Name: parentName, Prompt: "test prompt", Tools: []string{probeName}, Callable: parentCallable}
	cat := &Catalog{Agents: map[string]Definition{parentName: parent}}
	for _, d := range defs {
		cat.Agents[d.Name] = d
	}
	h.params.Catalog = cat
	h.params.Definition = parent
	return h
}

func sub(name, model string, callable ...string) Definition {
	return Definition{Name: name, Description: name + " helper", Prompt: name + " prompt", Model: "fake/" + model, Tools: []string{probeName}, Callable: callable}
}

func agentCall(id, name, prompt, model string) llm.ToolCall {
	args := map[string]string{tool.ArgAgent: name, tool.ArgPrompt: prompt}
	if model != "" {
		args[tool.ArgModel] = model
	}
	b, _ := json.Marshal(args)
	return llmtest.Call(id, tool.AgentName, string(b))
}

func (h *harness) eventsCopy() []Event {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]Event(nil), h.events...)
}

func requestsFor(h *harness, model string) []llmtest.Request {
	var out []llmtest.Request
	for _, r := range h.srv.Requests() {
		if r.Model == model {
			out = append(out, r)
		}
	}
	return out
}

func hasTool(req llmtest.Request, name string) bool {
	for _, d := range req.Tools {
		if d.Function.Name == name {
			return true
		}
	}
	return false
}

func TestSubagentsRunInParallel(t *testing.T) {
	h := newSubHarness(t, []string{"alpha", "beta"}, sub("alpha", "model-a"), sub("beta", "model-b"))
	barrier := llmtest.NewBarrier(t, 2)
	h.srv.Route(llmtest.ByModel("model-a"), barrier.Hold(llmtest.TextReply("from alpha")))
	h.srv.Route(llmtest.ByModel("model-b"), barrier.Hold(llmtest.TextReply("from beta")))
	h.srv.Enqueue(llmtest.ToolReply(agentCall("c1", "alpha", "task A", ""), agentCall("c2", "beta", "task B", "")), llmtest.TextReply("done"))

	if text, err := h.run(context.Background()); err != nil || text != "done" {
		t.Fatalf("%q %v", text, err)
	}
	parentReqs := requestsFor(h, "model-x")
	if len(parentReqs) != 2 {
		t.Fatalf("parent requests %d", len(parentReqs))
	}
	first := parentReqs[0]
	if !hasTool(first, tool.AgentName) {
		t.Fatal("parent has no agent tool")
	}
	for _, d := range first.Tools {
		if d.Function.Name == tool.AgentName && (!strings.Contains(d.Function.Description, "- alpha: alpha helper") || !strings.Contains(string(d.Function.Parameters), `"enum":["alpha","beta"]`)) {
			t.Fatalf("agent tool %s %s", d.Function.Description, d.Function.Parameters)
		}
	}
	msgs := toolMessages(t, parentReqs[1])
	if len(msgs) != 2 || msgs[0].ToolCallID != "c1" || msgs[0].Content != "from alpha" || msgs[1].Content != "from beta" {
		t.Fatalf("tool messages %+v", msgs)
	}
	for model, wantPrompt := range map[string]string{"model-a": "alpha prompt", "model-b": "beta prompt"} {
		reqs := requestsFor(h, model)
		if len(reqs) != 1 || !strings.HasPrefix(reqs[0].Messages[0].Content, wantPrompt) || hasTool(reqs[0], tool.AgentName) {
			t.Fatalf("%s requests %+v", model, reqs)
		}
	}

	var parentID string
	subAgents := map[string]bool{}
	for _, ev := range h.eventsCopy() {
		switch {
		case ev.Agent == parentName:
			if parentID == "" {
				parentID = ev.RunID
			}
			if ev.ParentRunID != "" {
				t.Fatalf("parent event with parent id %+v", ev)
			}
		case ev.ParentRunID != parentID || ev.RunID == parentID:
			t.Fatalf("subagent event %+v, parent run %s", ev, parentID)
		default:
			subAgents[ev.Agent] = true
		}
	}
	if !subAgents["alpha"] || !subAgents["beta"] {
		t.Fatalf("subagent events from %v", subAgents)
	}
}

func TestSubagentModelOverride(t *testing.T) {
	h := newSubHarness(t, []string{"alpha"}, sub("alpha", "model-a"))
	h.srv.Route(llmtest.ByModel("model-small"), llmtest.TextReply("small answer"))
	h.srv.Route(llmtest.ByModel("model-a"), llmtest.TextReply("own answer"))
	h.srv.Enqueue(llmtest.ToolReply(
		agentCall("c1", "alpha", "x", "small"),
		agentCall("c2", "alpha", "y", ""),
		agentCall("c3", "alpha", "z", "huge"),
	), llmtest.TextReply("done"))
	if _, err := h.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := len(h.srv.Requests()); n != 4 {
		t.Fatalf("requests %d, want 4 (bad model must not run)", n)
	}
	msgs := toolMessages(t, requestsFor(h, "model-x")[1])
	if msgs[0].Content != "small answer" || msgs[1].Content != "own answer" || !strings.Contains(msgs[2].Content, `model "huge" is not a configured alias`) {
		t.Fatalf("tool messages %+v", msgs)
	}
}

func TestSubagentPermissions(t *testing.T) {
	t.Run("not callable", func(t *testing.T) {
		h := newSubHarness(t, []string{"alpha"}, sub("alpha", "model-a"), sub("beta", "model-b"))
		h.srv.Route(llmtest.ByModel("model-a"), llmtest.TextReply("ok"))
		h.srv.Enqueue(llmtest.ToolReply(agentCall("c1", "beta", "x", ""), agentCall("c2", "alpha", "y", "")), llmtest.TextReply("done"))
		if _, err := h.run(context.Background()); err != nil {
			t.Fatal(err)
		}
		if len(requestsFor(h, "model-b")) != 0 {
			t.Fatal("beta ran")
		}
		msgs := toolMessages(t, requestsFor(h, "model-x")[1])
		if !strings.Contains(msgs[0].Content, `agent "beta" is not callable by parent`) || hasTool(requestsFor(h, "model-a")[0], tool.AgentName) {
			t.Fatalf("messages %+v", msgs)
		}
	})
	t.Run("no callable agents means no tool", func(t *testing.T) {
		h := newSubHarness(t, nil)
		h.srv.Enqueue(llmtest.ToolReply(agentCall("c1", "alpha", "x", "")), llmtest.TextReply("done"))
		if _, err := h.run(context.Background()); err != nil {
			t.Fatal(err)
		}
		reqs := h.srv.Requests()
		if hasTool(reqs[0], tool.AgentName) || !strings.Contains(toolMessages(t, reqs[1])[0].Content, "not available") {
			t.Fatalf("agent tool offered or ran: %+v", reqs)
		}
	})
	t.Run("depth limit", func(t *testing.T) {
		h := newSubHarness(t, []string{"two"}, sub("two", "model-2", "three"), sub("three", "model-3", "two"))
		h.srv.Route(llmtest.ByModel("model-2"), llmtest.ToolReply(agentCall("d2", "three", "go deeper", "")), llmtest.TextReply("two done"))
		h.srv.Route(llmtest.ByModel("model-3"), llmtest.ToolReply(agentCall("d3", "two", "too deep", "")), llmtest.TextReply("three done"))
		h.srv.Enqueue(llmtest.ToolReply(agentCall("d1", "two", "start", "")), llmtest.TextReply("done"))
		if _, err := h.run(context.Background()); err != nil {
			t.Fatal(err)
		}
		// The third run in the chain is not offered the agent tool; a call anyway is refused.
		three := requestsFor(h, "model-3")
		if len(three) != 2 || hasTool(three[0], tool.AgentName) || !strings.Contains(toolMessages(t, three[1])[0].Content, "not available") {
			t.Fatalf("model-3 requests %+v", three)
		}
		if !hasTool(requestsFor(h, "model-2")[0], tool.AgentName) {
			t.Fatal("second run in the chain lost the agent tool")
		}
		if len(requestsFor(h, "model-2")) != 2 {
			t.Fatal("depth limit started a fourth run")
		}
	})
}

func TestSubagentFailure(t *testing.T) {
	h := newSubHarness(t, []string{"alpha"}, sub("alpha", "model-a"))
	h.srv.Route(llmtest.ByModel("model-a"), llmtest.Status(http.StatusBadRequest, nil, `{"error":"bad"}`))
	h.srv.Enqueue(llmtest.ToolReply(agentCall("c1", "alpha", "x", "")), llmtest.TextReply("recovered"))
	text, err := h.run(context.Background())
	if err != nil || text != "recovered" {
		t.Fatalf("%q %v", text, err)
	}
	msg := toolMessages(t, requestsFor(h, "model-x")[1])[0]
	if !strings.HasPrefix(msg.Content, errorPrefix) || !strings.Contains(msg.Content, "subagent alpha failed") || !strings.Contains(msg.Content, "400") {
		t.Fatalf("message %q", msg.Content)
	}
}

func TestSubagentCancel(t *testing.T) {
	h := newSubHarness(t, []string{"alpha", "beta"}, sub("alpha", "model-a"), sub("beta", "model-b"))
	arrived := make(chan struct{}, 2)
	stall := func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(llmtest.Events(llmtest.Text("thinking"))))
		w.(http.Flusher).Flush()
		arrived <- struct{}{}
		<-r.Context().Done()
	}
	h.srv.Route(llmtest.ByModel("model-a"), stall)
	h.srv.Route(llmtest.ByModel("model-b"), stall)
	h.srv.Enqueue(llmtest.ToolReply(agentCall("c1", "alpha", "x", ""), agentCall("c2", "beta", "y", "")))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		for range 2 {
			select {
			case <-arrived:
			case <-time.After(10 * time.Second):
			}
		}
		cancel()
	}()
	if _, err := h.run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v", err)
	}
	stopped := map[string]bool{}
	for _, ev := range h.eventsCopy() {
		if ev.Kind == EventRunFinished && ev.ParentRunID != "" && strings.Contains(ev.Error, context.Canceled.Error()) {
			stopped[ev.Agent] = true
		}
	}
	if !stopped["alpha"] || !stopped["beta"] {
		t.Fatalf("subagents not cancelled: %v", stopped)
	}
	assertHistory(t, h.params.Conversation.Messages)
	followUp(t, h, 2)
}

func TestGuardSeesSubagentName(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "guard.log")
	script := filepath.Join(dir, "guard.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ncat >> '"+log+"'\necho >> '"+log+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	shell := sub("shell", "model-s")
	shell.Tools = []string{tool.BashName}
	h := newSubHarness(t, []string{"shell"}, shell)
	h.params.Tools = tool.NewRegistry(h.probe, tool.Bash{Cwd: h.dir, Guard: guard.Guard{Command: script, Timeout: 5 * time.Second}, Timeout: 5 * time.Second, MaxTimeout: 5 * time.Second})
	h.srv.Route(llmtest.ByModel("model-s"), llmtest.ToolReply(llmtest.Call("b1", tool.BashName, `{"command":"echo hi"}`)), llmtest.TextReply("ran"))
	h.srv.Enqueue(llmtest.ToolReply(agentCall("c1", "shell", "run echo", "")), llmtest.TextReply("done"))
	if _, err := h.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"agent":"shell"`) || strings.Contains(string(data), parentName) {
		t.Fatalf("guard input %s", data)
	}
}
