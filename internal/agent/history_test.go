package agent

import (
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
)

func TestRepairHistory(t *testing.T) {
	msgs := []llm.Message{
		{Role: llm.RoleUser, Content: "go"},
		{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{llmtest.Call("a", probeName, "{}"), llmtest.Call("b", probeName, "{}")}},
		{Role: llm.RoleTool, ToolCallID: "b", Content: "done b"},
		{Role: llm.RoleTool, ToolCallID: "stray", Content: "no call"},
		{Role: llm.RoleUser, Content: "next"},
		{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{llmtest.Call("c", probeName, "{}")}},
	}
	got := RepairHistory(msgs)
	assertHistory(t, got)
	if len(got) != 7 || got[2].ToolCallID != "b" || got[3].ToolCallID != "a" || got[3].Content != errorPrefix+cancelledResult || got[6].ToolCallID != "c" {
		t.Fatalf("repaired %+v", got)
	}
	if valid := RepairHistory(got); len(valid) != len(got) {
		t.Fatalf("repairing valid history changed it: %+v", valid)
	}
}
