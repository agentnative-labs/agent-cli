package agent

import (
	"context"
	"slices"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/claudecodetest"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

// callIDs returns the call id of each subagent run_started and of each primary agent tool_started.
func callIDs(h *harness) (started, called []string) {
	for _, ev := range h.eventsCopy() {
		switch {
		case ev.Kind == EventRunStarted && ev.ParentRunID != "":
			started = append(started, ev.CallID)
		case ev.Kind == EventToolStarted && ev.ParentRunID == "" && ev.Tool == tool.AgentName:
			called = append(called, ev.CallID)
		}
	}
	slices.Sort(started)
	slices.Sort(called)
	return started, called
}

func TestSubagentRunStartedCarriesCallID(t *testing.T) {
	h := newSubHarness(t, []string{"alpha"}, sub("alpha", "model-a"))
	h.srv.Route(llmtest.ByModel("model-a"), llmtest.TextReply("ok"), llmtest.TextReply("ok"))
	h.srv.Enqueue(llmtest.ToolReply(agentCall("c1", "alpha", "one", ""), agentCall("c2", "alpha", "two", "")), llmtest.TextReply("done"))
	if _, err := h.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	started, called := callIDs(h)
	if want := []string{"c1", "c2"}; !slices.Equal(started, want) || !slices.Equal(called, want) {
		t.Fatalf("run_started call ids %q, agent tool call ids %q, want %q", started, called, want)
	}
}

func TestSubagentRunStartedCarriesTaskText(t *testing.T) {
	h := newSubHarness(t, []string{"alpha"}, sub("alpha", "model-a"))
	h.srv.Route(llmtest.ByModel("model-a"), llmtest.TextReply("ok"))
	h.srv.Enqueue(llmtest.ToolReply(agentCall("c1", "alpha", "line one\nline two", "")), llmtest.TextReply("done"))
	if _, err := h.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	var primary, subagents int
	for _, ev := range h.eventsCopy() {
		if ev.Kind != EventRunStarted {
			continue
		}
		if ev.ParentRunID == "" {
			primary++
		} else {
			subagents++
		}
		if want := map[bool]string{true: "line one\nline two", false: ""}[ev.ParentRunID != ""]; ev.Prompt != want {
			t.Fatalf("run_started of %q (parent %q) has prompt %q, want %q", ev.Agent, ev.ParentRunID, ev.Prompt, want)
		}
	}
	if primary != 1 || subagents != 1 {
		t.Fatalf("%d primary and %d subagent run_started events, want 1 each", primary, subagents)
	}
}

func TestBridgedSubagentRunStartedCarriesCallID(t *testing.T) {
	h := newBridgedParent(t, sub("alpha", "model-a"))
	h.srv.Route(llmtest.ByModel("model-a"), llmtest.TextReply("from alpha"))
	h.params.Prompt = script(
		claudecodetest.Turn{Calls: []claudecodetest.Call{delegate("alpha", "task")}},
		claudecodetest.Turn{Text: "done"},
	)
	if _, err := h.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	started, called := callIDs(h)
	if len(started) != 1 || started[0] == "" || !slices.Equal(started, called) {
		t.Fatalf("run_started call ids %q, agent tool call ids %q", started, called)
	}
}
