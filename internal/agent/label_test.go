package agent

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/agentnative-labs/agent-cli/internal/claudecodetest"
	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

func describedCall(id, name, prompt, description string) llm.ToolCall {
	b, _ := json.Marshal(map[string]string{tool.ArgAgent: name, tool.ArgPrompt: prompt, tool.ArgDescription: description})
	return llmtest.Call(id, tool.AgentName, string(b))
}

// subagentLabels returns the label of each subagent run_started event, in event order.
func subagentLabels(h *harness, agentName string) []string {
	var out []string
	for _, ev := range h.eventsCopy() {
		if ev.Kind == EventRunStarted && ev.ParentRunID != "" && ev.Agent == agentName {
			out = append(out, ev.Label)
		}
	}
	return out
}

// assertDescriptionProperty checks that the tool schema offers description as an optional string.
func assertDescriptionProperty(t *testing.T, schema []byte) {
	t.Helper()
	var s struct {
		Properties map[string]struct{ Type, Description string }
		Required   []string
	}
	if err := json.Unmarshal(schema, &s); err != nil {
		t.Fatal(err)
	}
	p, ok := s.Properties[tool.ArgDescription]
	if !ok || p.Type != tool.TypeString || p.Description != descriptionArgText || slices.Contains(s.Required, tool.ArgDescription) {
		t.Fatalf("description property %+v, required %v", p, s.Required)
	}
}

func TestSubagentLabelOnRunStarted(t *testing.T) {
	h := newSubHarness(t, []string{"alpha"}, sub("alpha", "model-a"))
	h.srv.Route(llmtest.ByModel("model-a"), slices.Repeat([]llmtest.Handler{llmtest.TextReply("ok")}, 5)...)
	long := strings.Repeat("abcdefghij", 6)
	h.srv.Enqueue(llmtest.ToolReply(
		describedCall("c1", "alpha", "ignored prompt", "map the auth flow"),
		agentCall("c2", "alpha", "first prompt line\nsecond line", ""),
		describedCall("c3", "alpha", "p3", "line one\nline two"),
		describedCall("c4", "alpha", "p4", long),
		describedCall("c5", "alpha", "p5", "tab\x1b[31m\x00 here"),
	), llmtest.TextReply("done"))
	if _, err := h.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := subagentLabels(h, "alpha")
	slices.Sort(got)
	want := []string{"first prompt line", "line one", "map the auth flow", "tab[31m here", tool.Label(long, "")}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("labels %q, want %q", got, want)
	}
	if w := ansi.StringWidth(tool.Label(long, "")); w > tool.LabelMaxWidth {
		t.Fatalf("label of %d cells", w)
	}
	for _, ev := range h.eventsCopy() {
		data, _ := json.Marshal(ev)
		if has := strings.Contains(string(data), `"label":`); has != (ev.Label != "") {
			t.Fatalf("label field in JSON %s", data)
		}
		if ev.ParentRunID == "" && ev.Label != "" {
			t.Fatalf("primary event with a label: %+v", ev)
		}
		if ev.Kind != EventRunStarted && ev.Label != "" {
			t.Fatalf("label on %s", ev.Kind)
		}
	}
}

func TestAgentToolSchemaOffersDescription(t *testing.T) {
	h := newSubHarness(t, []string{"alpha"}, sub("alpha", "model-a"))
	h.srv.Enqueue(llmtest.TextReply("hi"))
	if _, err := h.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, d := range h.srv.Requests()[0].Tools {
		if d.Function.Name == tool.AgentName {
			assertDescriptionProperty(t, d.Function.Parameters)
			return
		}
	}
	t.Fatal("no agent tool in the request")
}

func TestBridgedSubagentLabelAndSchema(t *testing.T) {
	h := newBridgedParent(t, sub("alpha", "model-a"), bridgedSub("beta", "model-b"))
	h.srv.Route(llmtest.ByModel("model-a"), llmtest.TextReply("from alpha"))
	described := ccCall(tool.AgentName, map[string]string{tool.ArgAgent: "beta", tool.ArgPrompt: script(claudecodetest.Turn{Text: "from beta"}), tool.ArgDescription: "check the bridge"})
	h.params.Prompt = script(
		claudecodetest.Turn{Parallel: true, Calls: []claudecodetest.Call{delegate("alpha", "task A\nmore"), described}},
		claudecodetest.Turn{Text: "done"},
	)
	if _, err := h.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := subagentLabels(h, "alpha"); !slices.Equal(got, []string{"task A"}) {
		t.Fatalf("alpha labels %q", got)
	}
	if got := subagentLabels(h, "beta"); !slices.Equal(got, []string{"check the bridge"}) {
		t.Fatalf("beta labels %q", got)
	}
	for _, raw := range recordsFor(t, h, bridgedModel)[0].Tools {
		var tl struct {
			Name        string
			InputSchema json.RawMessage
		}
		if err := json.Unmarshal(raw, &tl); err != nil {
			t.Fatal(err)
		}
		if tl.Name == tool.AgentName {
			assertDescriptionProperty(t, tl.InputSchema)
			return
		}
	}
	t.Fatal("no agent tool offered to Claude Code")
}
