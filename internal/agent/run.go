package agent

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/snapshot"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

const (
	maxParallelTools = 8
	cancelledResult  = "cancelled"
	errorPrefix      = "Error: "
)

var ErrOutputCutOff = errors.New("model output was cut off (finish_reason length)")

var errEmptyAnswer = errors.New("the model returned an empty answer")

type run struct {
	RunParams
	id      string
	allowed map[string]bool
	// submitted is when the prompt was handed in, before the reload and the snapshot delay the request.
	submitted time.Time
	// bridged holds the delivered messages and replies of an interactive Claude Code
	// process in the order they happened.
	bridged []llm.Message
	// tracked is a top-level run's hold on the snapshot store; nil while reviews are not tracked.
	tracked *snapshot.Run
}

// Run appends the prompt to the conversation and loops model and tools until the
// model answers without tool calls.
func Run(ctx context.Context, p RunParams) (string, error) {
	r := &run{RunParams: p, id: cmp.Or(p.id, rand.Text()), allowed: map[string]bool{}, submitted: p.now()}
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
		if err == nil && p.Bare && strings.TrimSpace(text) == "" {
			err = errEmptyAnswer
		}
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
	if prompt := r.systemPrompt(); prompt != "" {
		sys := llm.Message{Role: llm.RoleSystem, Content: prompt}
		if len(conv.Messages) > 0 && conv.Messages[0].Role == llm.RoleSystem {
			conv.Messages[0] = sys
		} else {
			conv.Messages = slices.Insert(conv.Messages, 0, sys)
		}
	}
	conv.Messages = append(conv.Messages, llm.Message{Role: llm.RoleUser, Content: r.Prompt, Images: r.Images, Time: r.submitted})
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
		msg.Time = r.now()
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
		results, returned := r.runCalls(ctx, msg.ToolCalls)
		for i, c := range msg.ToolCalls {
			content := results[i].Text
			if results[i].IsError {
				content = errorPrefix + content
			}
			conv.Messages = append(conv.Messages, llm.Message{Role: llm.RoleTool, ToolCallID: c.ID, Content: content, Time: returned[i]})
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

// systemPrompt is empty for a bare run.
func (r *run) systemPrompt() string {
	if r.Bare {
		return ""
	}
	return SystemPrompt(r.Definition, r.Cwd, time.Now(), r.Catalog)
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

// execute returns exactly one result per call, in call order, and when each returned. Calls
// run in order when the batch writes files, since the model may depend on that order;
// otherwise they run concurrently. Calls that never ran get a cancelled or interrupted result.
func (r *run) execute(ctx context.Context, calls []llm.ToolCall) ([]tool.Result, []time.Time) {
	results := make([]tool.Result, len(calls))
	returned := make([]time.Time, len(calls))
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
			returned[i] = r.now()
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
				returned[i] = r.now()
			})
		}
		wg.Wait()
	}
	for i := range results {
		if !ran[i] {
			results[i], returned[i] = notRun(ctx), r.now()
			if !sequential {
				r.emitToolFinished(calls[i], time.Now(), results[i])
			}
		}
	}
	return results, returned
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
