package agent

import (
	"slices"

	"github.com/agentnative-labs/agent-cli/internal/llm"
)

// RepairHistory adds a cancelled result for every assistant tool call without one and
// drops tool messages that answer no call, so a stored conversation is a valid request.
func RepairHistory(msgs []llm.Message) []llm.Message {
	out := make([]llm.Message, 0, len(msgs))
	var pending []string
	flush := func() {
		for _, id := range pending {
			out = append(out, llm.Message{Role: llm.RoleTool, ToolCallID: id, Content: errorPrefix + cancelledResult})
		}
		pending = nil
	}
	for _, m := range msgs {
		if m.Role == llm.RoleTool {
			if i := slices.Index(pending, m.ToolCallID); i >= 0 {
				pending = slices.Delete(pending, i, i+1)
				out = append(out, m)
			}
			continue
		}
		flush()
		out = append(out, m)
		for _, c := range m.ToolCalls {
			pending = append(pending, c.ID)
		}
	}
	flush()
	return out
}
