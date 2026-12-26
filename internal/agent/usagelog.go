package agent

import "github.com/agentnative-labs/agent-cli/internal/tool"

// recordUsage logs a call the agent was allowed to make; rejected calls say nothing about tool use.
func (r *run) recordUsage(name string, res tool.Result) {
	if r.allowed[name] {
		r.ToolLog.Record(r.Definition.Name, name, res.IsError)
	}
}
