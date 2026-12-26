package agent

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/config"
	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/session"
	"github.com/agentnative-labs/agent-cli/internal/snapshot"
	"github.com/agentnative-labs/agent-cli/internal/tool"
	"github.com/agentnative-labs/agent-cli/internal/toollog"
)

const (
	maxParallelTools = 8
	cancelledResult  = "cancelled"
	errorPrefix      = "Error: "
)

var ErrOutputCutOff = errors.New("model output was cut off (finish_reason length)")

// Conversation is the message history; it survives across runs so a caller can continue it.
type Conversation struct {
	Messages []llm.Message
	// ClaudeCode is the session that continues the conversation on a claude-code provider.
	ClaudeCode *session.ClaudeCode
}

type RunParams struct {
	Definition   Definition
	Conversation *Conversation
	Prompt       string
	// Images are the user's attachments to Prompt; they are shown to the model during
	// this run only and never stored in the conversation.
	Images []llm.Image
	// Label names a subagent run's task for display; the run_started event carries it.
	Label string
	// CallID is the parent's tool call that started a subagent run; run_started carries it.
	CallID      string
	Tools       *tool.Registry
	Config      *config.Config
	Client      *llm.Client
	Sink        Sink
	ParentRunID string
	Cwd         string
	// Model overrides the definition's and the config's model when set.
	Model string
	// Catalog provides subagents, skills and the user AGENTS.md; nil disables them.
	Catalog *Catalog
	// Loader, when set, loads a snapshot at run start that replaces Config, Catalog,
	// Tools and Definition, which is looked up by its name. Subagents inherit it.
	Loader *Loader
	// Interactive marks the TUI's multi-turn primary conversation, which the
	// claude-code provider keeps in a stored Claude Code session.
	Interactive bool
	// Inbox, when set, delivers messages to the running primary; subagents never get one.
	Inbox *Inbox
	// Subscriptions resolves providers that sign in; nil makes their models fail. Subagents inherit it.
	Subscriptions Subscriptions
	// ToolLog records every tool call; nil records nothing. Subagents inherit it.
	ToolLog *toollog.Log

	// depth is the number of ancestor runs; the primary agent has none.
	depth int
	// id is the run id chosen by the caller, so a parent can look up a subagent run's review.
	id string
	// gate is the top-level run's review gate, shared with its subagents; nil when off.
	gate *reviewGate
}

type run struct {
	RunParams
	id      string
	allowed map[string]bool
	// bridged holds the delivered messages and replies of an interactive Claude Code
	// process in the order they happened.
	bridged []llm.Message
	// tracked is a top-level run's hold on the snapshot store; nil while reviews are not tracked.
	tracked *snapshot.Run
}

// Run appends the prompt to the conversation and loops model and tools until the
// model answers without tool calls.
func Run(ctx context.Context, p RunParams) (string, error) {
	r := &run{RunParams: p, id: cmp.Or(p.id, rand.Text()), allowed: map[string]bool{}}
	start := time.Now()
	warnings, err := r.refresh()
	started := Event{Kind: EventRunStarted, Label: p.Label, CallID: p.CallID}
	if err == nil {
		started.Model = r.modelRef()
		started.ContextWindow = r.Config.ContextWindow(started.Model)
		started.Profile = r.Config.Active
		started.Provider = r.providerName()
	}
	if p.ParentRunID != "" {
		started.Prompt = p.Prompt
	}
	r.emit(started)
	for _, w := range warnings {
		r.emit(Event{Kind: EventWarning, Text: w})
	}
	text := ""
	if err == nil {
		// Before any tool runs, so the first baseline cannot include this run's own edits.
		if p.ParentRunID == "" {
			r.trackReviews(ctx)
			r.startGate()
		}
		text, err = r.dispatch(ctx)
	}
	// A subagent's review is read and forgotten by runSubagent once it returns.
	if p.ParentRunID == "" {
		r.endReviews(ctx)
	}
	ev := Event{Kind: EventRunFinished, DurationMS: durationMS(start)}
	if err != nil {
		ev.IsError, ev.Error = true, err.Error()
	}
	r.emit(ev)
	return text, err
}

func (r *run) loop(ctx context.Context) (string, error) {
	req, err := r.request()
	if err != nil {
		return "", err
	}
	conv := r.Conversation
	// Rebuilt every run so edits to the definition, AGENTS.md and skills apply to a
	// continued conversation too, including one resumed without a system message.
	sys := llm.Message{Role: llm.RoleSystem, Content: SystemPrompt(r.Definition, r.Cwd, time.Now(), r.Catalog)}
	if len(conv.Messages) > 0 && conv.Messages[0].Role == llm.RoleSystem {
		conv.Messages[0] = sys
	} else {
		conv.Messages = slices.Insert(conv.Messages, 0, sys)
	}
	conv.Messages = append(conv.Messages, llm.Message{Role: llm.RoleUser, Content: r.Prompt, Images: r.Images})
	// Images are shown during their turn only; this also covers a failed request, so a
	// backend that rejects images cannot leave the conversation unusable.
	defer func() { conv.Messages = dropTurnState(conv.Messages) }()

	steps := r.Config.Limits.MaxSteps
	for step := 1; step <= steps; step++ {
		resp, err := r.stream(ctx, &req)
		if err != nil {
			return "", err
		}
		if resp.Usage != nil {
			r.emit(Event{Kind: EventUsage, Usage: resp.Usage})
		}
		msg := resp.Message
		if resp.FinishReason == llm.FinishLength {
			// Drop cut-off tool calls (no results, partial arguments) and an empty message strict backends reject.
			if msg.ToolCalls = nil; msg.Content != "" {
				conv.Messages = append(conv.Messages, msg)
			}
			return msg.Content, ErrOutputCutOff
		}
		conv.Messages = append(conv.Messages, msg)
		if len(msg.ToolCalls) == 0 {
			// Waiting messages continue the turn, unless no request is left to answer them.
			if r.endTurn(ctx, step == steps) || step == steps {
				return msg.Content, nil
			}
			r.deliver()
			continue
		}
		results := r.runCalls(ctx, msg.ToolCalls)
		for i, c := range msg.ToolCalls {
			content := results[i].Text
			if results[i].IsError {
				content = errorPrefix + content
			}
			conv.Messages = append(conv.Messages, llm.Message{Role: llm.RoleTool, ToolCallID: c.ID, Content: content})
		}
		// Before the cancellation check, so a turn cancelled here still ends with a complete history.
		if images, ok := imageMessage(msg.ToolCalls, results); ok {
			conv.Messages = append(conv.Messages, images)
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		// After every tool message and the image message, the first point a user message is allowed.
		if step < steps {
			r.deliver()
		}
	}
	r.checkReviews(ctx, true)
	return "", errMaxSteps(r.Config.Limits.MaxSteps)
}

func errMaxSteps(n int) error {
	return fmt.Errorf("stopped after %d model round trips (limits.max_steps) without a final answer", n)
}

// refresh applies the loader's snapshot, if any, and returns its new warnings.
func (r *run) refresh() ([]string, error) {
	var warnings []string
	if r.Loader != nil {
		snap, w, err := r.Loader.Load()
		if err != nil {
			return nil, err
		}
		warnings = w
		def, err := snap.Catalog.Lookup(r.Definition.Name)
		if err != nil {
			return warnings, err
		}
		r.Definition, r.Config, r.Catalog = def, snap.Config, snap.Catalog
		if snap.Tools != nil {
			r.Tools = snap.Tools
		}
	}
	for _, name := range r.Definition.Tools {
		r.allowed[name] = true
	}
	r.allowed[tool.AgentName] = r.hasAgentTool()
	return warnings, nil
}

// modelRef is the model reference as written: the override, else the definition's.
func (r *run) modelRef() string {
	return cmp.Or(r.Model, r.Definition.ModelRef(r.Config))
}

// hasAgentTool is false at the depth limit, where every call would fail.
func (r *run) hasAgentTool() bool {
	return r.Catalog != nil && len(r.Definition.Callable) > 0 && r.depth+1 < maxDepth
}

func (r *run) request() (llm.Request, error) {
	if r.Definition.Err != nil {
		return llm.Request{}, fmt.Errorf("agent %s: %w", r.Definition.Name, r.Definition.Err)
	}
	model, err := r.Config.ResolveModel(r.modelRef())
	if err != nil {
		return llm.Request{}, err
	}
	ep, err := r.endpoint(model)
	if err != nil {
		return llm.Request{}, err
	}
	req := llm.Request{
		Endpoint:    ep,
		Model:       model.ID,
		Effort:      r.Definition.Effort,
		IdleTimeout: r.Config.Limits.StreamIdleTimeout,
	}
	for _, name := range r.Definition.Tools {
		t, ok := r.Tools.Get(name)
		if !ok {
			return llm.Request{}, fmt.Errorf("agent %s lists unknown tool %q", r.Definition.Name, name)
		}
		schema, err := json.Marshal(t.Schema())
		if err != nil {
			return llm.Request{}, err
		}
		req.Tools = append(req.Tools, llm.ToolDef{
			Type:     llm.ToolTypeFunction,
			Function: llm.FunctionDef{Name: name, Description: t.Description(), Parameters: schema},
		})
	}
	if r.hasAgentTool() {
		def, err := r.agentToolDef()
		if err != nil {
			return llm.Request{}, err
		}
		req.Tools = append(req.Tools, def)
	}
	return req, nil
}

func (r *run) onDelta(d llm.Delta) {
	switch d.Kind {
	case llm.DeltaFirstByte:
		r.emit(Event{Kind: EventStreamingStarted})
	case llm.DeltaText:
		r.emit(Event{Kind: EventTextDelta, Text: d.Text})
	case llm.DeltaReasoning:
		r.emit(Event{Kind: EventReasoningDelta, Text: d.Text})
	case llm.DeltaPlanUsage:
		r.emit(Event{Kind: EventPlanUsage, Provider: r.providerName(), Windows: d.Windows})
	}
}

// execute returns exactly one result per call, in call order. Calls run in order
// when the batch writes files, since the model may depend on that order;
// otherwise they run concurrently. Calls that never ran get a cancelled or interrupted result.
func (r *run) execute(ctx context.Context, calls []llm.ToolCall) []tool.Result {
	results := make([]tool.Result, len(calls))
	ran := make([]bool, len(calls))
	sequential := false
	for _, c := range calls {
		if c.Function.Name == tool.WriteName || c.Function.Name == tool.EditName || c.Function.Name == tool.ImageName {
			sequential = true
		}
	}
	if sequential {
		for i, c := range calls {
			if ctx.Err() != nil {
				break
			}
			r.emitToolStarted(c)
			results[i], ran[i] = r.runTool(ctx, c), true
		}
	} else {
		// Announced up front so the event order follows the model's call order, not goroutine scheduling.
		for _, c := range calls {
			r.emitToolStarted(c)
		}
		sem := make(chan struct{}, maxParallelTools)
		var wg sync.WaitGroup
		for i, c := range calls {
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
			}
			if ctx.Err() != nil {
				break
			}
			wg.Go(func() {
				defer func() { <-sem }()
				results[i], ran[i] = r.runTool(ctx, c), true
			})
		}
		wg.Wait()
	}
	for i := range results {
		if !ran[i] {
			results[i] = notRun(ctx)
			if !sequential {
				r.emitToolFinished(calls[i], time.Now(), results[i])
			}
		}
	}
	return results
}

func (r *run) emitToolStarted(c llm.ToolCall) {
	r.emit(Event{Kind: EventToolStarted, CallID: c.ID, Tool: c.Function.Name, Summary: tool.Summary(c.Function.Name, json.RawMessage(c.Function.Arguments))})
}

func (r *run) emitToolFinished(c llm.ToolCall, start time.Time, res tool.Result) {
	r.emit(Event{Kind: EventToolFinished, CallID: c.ID, Tool: c.Function.Name, Summary: tool.Summary(c.Function.Name, json.RawMessage(c.Function.Arguments)), DurationMS: durationMS(start), IsError: res.IsError})
}

// callTool executes one call as it arrives, outside a model batch: it assigns a call
// id and emits tool started, then runs it like the loop does.
func (r *run) callTool(ctx context.Context, name string, args json.RawMessage) tool.Result {
	c := llm.ToolCall{ID: rand.Text(), Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: name, Arguments: string(args)}}
	r.emitToolStarted(c)
	return r.runTool(ctx, c)
}

// runTool is the execution shared by the loop and the bridged path; it emits tool finished.
func (r *run) runTool(ctx context.Context, c llm.ToolCall) tool.Result {
	start := time.Now()
	name := c.Function.Name
	args := json.RawMessage(c.Function.Arguments)
	var res tool.Result
	switch {
	case !r.allowed[name]:
		res = tool.Result{Text: fmt.Sprintf("tool %q is not available to this agent", name), IsError: true}
	case name == tool.AgentName:
		res = r.runSubagent(ctx, c.ID, args)
	default:
		res = r.Tools.Run(ctx, name, tool.Call{Agent: r.Definition.Name, RunID: r.id, Args: args})
		r.recordRead(name, args, res)
	}
	res = noteInterrupt(ctx, res)
	r.recordUsage(name, res)
	r.emitToolFinished(c, start, res)
	return res
}

func durationMS(start time.Time) *int64 {
	ms := time.Since(start).Milliseconds()
	return &ms
}

func (r *run) emit(ev Event) {
	if r.Sink == nil {
		return
	}
	ev.RunID, ev.ParentRunID, ev.Agent, ev.Time = r.id, r.ParentRunID, r.Definition.Name, time.Now()
	r.Sink(ev)
}
