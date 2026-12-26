package agent

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/claudecodetest"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/tool"
	"github.com/agentnative-labs/agent-cli/internal/toollog"
)

func TestToolCallIsRecorded(t *testing.T) {
	h := newHarness(t, 5, llmtest.ToolReply(probeCall("c1", "a", 0), llmtest.Call("c2", "missing", `{}`)), llmtest.TextReply("done"))
	h.params.ToolLog = toollog.New(t.TempDir())
	if _, err := h.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	s, err := toollog.Read(h.params.ToolLog.Path)
	if err != nil {
		t.Fatal(err)
	}
	p := s.Tools[probeName]
	if len(s.Tools) != 1 || p.Calls != 1 || p.Errors != 0 || p.Agents[h.params.Definition.Name] != 1 {
		t.Fatalf("%+v", s.Tools)
	}
}

func TestSubagentToolCallIsRecorded(t *testing.T) {
	h := newSubHarness(t, []string{"alpha"}, sub("alpha", "model-a"))
	h.params.ToolLog = toollog.New(filepath.Join(t.TempDir(), "state"))
	h.srv.Route(llmtest.ByModel("model-a"), llmtest.ToolReply(probeCall("s1", "x", 0)), llmtest.TextReply("sub done"))
	h.srv.Enqueue(llmtest.ToolReply(agentCall("c1", "alpha", "task", "")), llmtest.TextReply("done"))
	if _, err := h.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	s, err := toollog.Read(h.params.ToolLog.Path)
	if err != nil {
		t.Fatal(err)
	}
	if p := s.Tools[probeName]; p == nil || p.Agents["alpha"] != 1 || p.Calls != 1 {
		t.Fatalf("probe %+v", s.Tools)
	}
	if a := s.Tools[tool.AgentName]; a == nil || a.Agents[parentName] != 1 {
		t.Fatalf("agent %+v", s.Tools)
	}
}

func TestBridgedToolCallIsRecorded(t *testing.T) {
	h := newBridgeHarness(t, "")
	h.params.ToolLog = toollog.New(filepath.Join(t.TempDir(), "state"))
	h.params.Prompt = script(
		claudecodetest.Turn{Calls: []claudecodetest.Call{ccCall(probeName, probeArgs{ID: "b1"})}},
		claudecodetest.Turn{Text: "done"},
	)
	if text, err := h.run(context.Background()); err != nil || text != "done" {
		t.Fatalf("%q %v", text, err)
	}
	s, err := toollog.Read(h.params.ToolLog.Path)
	if err != nil {
		t.Fatal(err)
	}
	if p := s.Tools[probeName]; p == nil || p.Calls != 1 || p.Agents[h.params.Definition.Name] != 1 {
		t.Fatalf("%+v", s.Tools)
	}
}
