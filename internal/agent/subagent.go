package agent

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

const (
	// maxDepth counts runs in a chain of subagent calls; the primary agent is the first.
	maxDepth = 3

	// maxListedDescriptionWidth bounds each agent's line in the agent tool description,
	// which is sent with every request and may come from a repository file.
	maxListedDescriptionWidth = 200

	agentToolDescription = "Delegate a task to a subagent. It starts with an empty conversation, so the prompt must contain everything it needs. Returns its final answer. Independent delegations can run in parallel.\n\nAgents:"
	modelArgDescription  = "Model alias overriding the agent's model for this call only."
	descriptionArgText   = "A three to five word label for this task, shown to the user."
	emptyAnswer          = "(the subagent finished without a text answer)"
)

type subagentArgs struct {
	Agent       string `json:"agent"`
	Prompt      string `json:"prompt"`
	Model       string `json:"model"`
	Description string `json:"description"`
}

func (r *run) agentSchema() tool.Schema {
	s := tool.Schema{
		Properties: map[string]tool.Property{
			tool.ArgAgent:       {Type: tool.TypeString, Enum: r.Definition.Callable},
			tool.ArgPrompt:      {Type: tool.TypeString},
			tool.ArgDescription: {Type: tool.TypeString, Description: descriptionArgText},
		},
		Required: []string{tool.ArgAgent, tool.ArgPrompt},
	}
	// An empty enum is invalid JSON Schema, so the model argument exists only with aliases.
	if aliases := r.Config.Aliases(); len(aliases) > 0 {
		s.Properties[tool.ArgModel] = tool.Property{Type: tool.TypeString, Description: modelArgDescription, Enum: aliases}
	}
	return s
}

func (r *run) agentToolDef() (llm.ToolDef, error) {
	schema, err := json.Marshal(r.agentSchema())
	if err != nil {
		return llm.ToolDef{}, err
	}
	var desc strings.Builder
	desc.WriteString(agentToolDescription)
	for _, name := range r.Definition.Callable {
		fmt.Fprintf(&desc, "\n- %s: %s", name, tool.TruncateCells(r.Catalog.Agents[name].Description, maxListedDescriptionWidth))
	}
	return llm.ToolDef{
		Type:     llm.ToolTypeFunction,
		Function: llm.FunctionDef{Name: tool.AgentName, Description: desc.String(), Parameters: schema},
	}, nil
}

// runSubagent runs the requested agent in process on a fresh conversation. Failures
// become error results so the caller can carry on.
func (r *run) runSubagent(ctx context.Context, callID string, args json.RawMessage) tool.Result {
	var a subagentArgs
	err := tool.Validate(r.agentSchema(), args)
	if err == nil {
		err = json.Unmarshal(args, &a)
	}
	if err != nil {
		return tool.Result{Text: fmt.Sprintf("invalid arguments for %s: %v", tool.AgentName, err), IsError: true}
	}
	if !slices.Contains(r.Definition.Callable, a.Agent) {
		return tool.Result{Text: fmt.Sprintf("agent %q is not callable by %s; callable: %s", a.Agent, r.Definition.Name, strings.Join(r.Definition.Callable, ", ")), IsError: true}
	}
	if a.Model != "" && !slices.Contains(r.Config.Aliases(), a.Model) {
		return tool.Result{Text: fmt.Sprintf("model %q is not a configured alias", a.Model), IsError: true}
	}
	if r.depth+1 >= maxDepth {
		return tool.Result{Text: fmt.Sprintf("subagent depth limit of %d reached; do the task yourself", maxDepth), IsError: true}
	}
	def, id := r.Catalog.Agents[a.Agent], rand.Text()
	if limit := r.Config.Limits.MaxReviews; def.Review && r.gate != nil && !r.gate.begin(limit) {
		return tool.Result{Text: fmt.Sprintf(reviewLimitText, limit), IsError: true}
	}
	if c := reviewTracker(r.Tools); c != nil && r.scope != nil {
		c.Bind(id, r.scope)
	}
	text, err := Run(ctx, RunParams{
		Definition:    def,
		Conversation:  &Conversation{},
		Prompt:        a.Prompt,
		Label:         tool.Label(a.Description, a.Prompt),
		CallID:        callID,
		Tools:         r.Tools,
		Config:        r.Config,
		Client:        r.Client,
		Sink:          r.Sink,
		ParentRunID:   r.id,
		Cwd:           r.Cwd,
		Model:         a.Model,
		Catalog:       r.Catalog,
		Loader:        r.Loader,
		Subscriptions: r.Subscriptions,
		ToolLog:       r.ToolLog,
		depth:         r.depth + 1,
		id:            id,
		gate:          r.gate,
		scope:         r.scope,
		basePin:       r.basePin,
	})
	r.finishReview(ctx, def, id, err)
	if err != nil {
		return tool.Result{Text: fmt.Sprintf("subagent %s failed: %v", a.Agent, err), IsError: true}
	}
	if text == "" {
		text = emptyAnswer
	}
	return tool.Result{Text: text}
}
