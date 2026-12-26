package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/claudecode"
	"github.com/agentnative-labs/agent-cli/internal/config"
	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/mcp"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

// maxBridgedSubagents caps concurrent agent calls per bridged run, since each may start
// another claude process. It is per run, so nested bridged runs cannot deadlock.
const maxBridgedSubagents = 4

// concurrentTools are the tools agent-cli itself runs concurrently; they get the
// readOnlyHint that Claude Code uses as its switch for parallel calls.
var concurrentTools = []string{tool.ReadName, tool.BashName, tool.AgentName, tool.WebFetchName, tool.OutlineName, tool.ChangesName}

var bridgeKinds = map[claudecode.EventKind]EventKind{
	claudecode.EventWaiting:          EventWaiting,
	claudecode.EventStreamingStarted: EventStreamingStarted,
	claudecode.EventTextDelta:        EventTextDelta,
	claudecode.EventReasoningDelta:   EventReasoningDelta,
	claudecode.EventUsage:            EventUsage,
	claudecode.EventWarning:          EventWarning,
	claudecode.EventRateLimit:        EventWarning,
	claudecode.EventInterrupted:      EventInterrupted,
}

// dispatch sends the run through Claude Code when its model's provider is of that
// type. It runs after the snapshot is loaded, so reloads and model overrides apply.
func (r *run) dispatch(ctx context.Context) (string, error) {
	if r.Definition.Err == nil {
		if m, err := r.Config.ResolveModel(r.modelRef()); err == nil && m.Provider.Type == config.ProviderClaudeCode {
			return r.bridge(ctx, m)
		}
	}
	return r.loop(ctx)
}

func (r *run) bridge(ctx context.Context, m config.Model) (string, error) {
	if e := r.Definition.Effort; e != "" && !slices.Contains(claudecode.Efforts, e) {
		return "", fmt.Errorf("agent %s: effort %q is not supported by the %s provider; use one of %s",
			r.Definition.Name, e, config.ProviderClaudeCode, strings.Join(claudecode.Efforts, ", "))
	}
	req, err := r.request()
	if err != nil {
		return "", err
	}
	tools := make([]mcp.Tool, 0, len(req.Tools))
	for _, d := range req.Tools {
		tools = append(tools, mcp.Tool{Name: d.Function.Name, Description: d.Function.Description, InputSchema: d.Function.Parameters, ReadOnly: slices.Contains(concurrentTools, d.Function.Name)})
	}
	p := claudecode.Params{
		Command:            m.Provider.Command,
		AppendSystemPrompt: m.Provider.AppendsSystemPrompt(),
		SystemPrompt:       SystemPrompt(r.Definition, r.Cwd, time.Now(), r.Catalog),
		Prompt:             r.Prompt,
		Images:             mcpImages(r.Images),
		Model:              m.ID,
		Effort:             r.Definition.Effort,
		MaxTurns:           r.Config.Limits.MaxSteps,
		Cwd:                r.Cwd,
		Tools:              tools,
		Call:               r.bridgedCall(make(chan struct{}, maxBridgedSubagents)),
	}
	if r.Interactive {
		return r.converse(ctx, m.ProviderName, p)
	}
	text, _, err := r.claude(ctx, m.ProviderName, p)
	return text, err
}

// claude runs Claude Code once and maps its errors; kept is claudecode.Run's.
func (r *run) claude(ctx context.Context, provider string, p claudecode.Params) (string, bool, error) {
	text, kept, err := claudecode.Run(ctx, p, func(ev claudecode.Event) {
		if ev.Kind == claudecode.EventReply {
			r.bridged = append(r.bridged, llm.Message{Role: llm.RoleAssistant, Content: ev.Text})
			return
		}
		if ev.Kind == claudecode.EventPlanUsage {
			r.emit(Event{Kind: EventPlanUsage, Provider: provider, Windows: ev.Windows})
			return
		}
		if ev.Kind == claudecode.EventRateLimit && r.Loader != nil && !r.Loader.Changed(ev.Text) {
			return
		}
		r.emit(Event{Kind: bridgeKinds[ev.Kind], Text: ev.Text, Usage: ev.Usage})
	})
	switch {
	case ctx.Err() != nil:
		return "", kept, ctx.Err()
	case errors.Is(err, claudecode.ErrMaxTurns):
		r.checkReviews(ctx, true)
		return "", kept, errMaxSteps(r.Config.Limits.MaxSteps)
	case err != nil:
		return "", kept, fmt.Errorf("provider %s: %w", provider, err)
	}
	return text, kept, nil
}

// bridgedCall runs each MCP tool call as it arrives; agent calls wait for a slot.
func (r *run) bridgedCall(subagents chan struct{}) mcp.Handler {
	return func(ctx context.Context, name string, args json.RawMessage) mcp.Result {
		// Claude Code can still send a call while it is being stopped.
		if ctx.Err() != nil {
			return mcp.Result{Text: cancelledResult, IsError: true}
		}
		if name == tool.AgentName {
			select {
			case subagents <- struct{}{}:
				defer func() { <-subagents }()
			case <-ctx.Done():
				return mcp.Result{Text: cancelledResult, IsError: true}
			}
		}
		res := r.callTool(ctx, name, args)
		out := mcp.Result{Text: res.Text, IsError: res.IsError}
		if res.Image != nil {
			out.Image = &mcp.Image{MIME: res.Image.MIME, Data: res.Image.Data}
		}
		return out
	}
}
