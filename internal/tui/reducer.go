package tui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/semiherdogan/agent-cli/internal/agent"
	"github.com/semiherdogan/agent-cli/internal/tool"
)

const (
	errorMarker     = " (error)"
	cancelledLine   = "cancelled"
	errorLinePrefix = "error: "
	tenth           = 100 * time.Millisecond

	toolNameMaxWidth = 40

	requestsUnit  = " requests"
	inTokensUnit  = " in"
	outTokensUnit = " out"
)

type toolCall struct {
	id, name, summary string
	start             time.Time
}

func (t toolCall) activity() string { return toolActivity(t.name, t.summary) }

type turnTotals struct {
	requests, usages, prompt, completion int
}

type runState struct {
	id, parent, agent string
	phase             string
	since, start      time.Time
	tools             []toolCall
	// tokens sums the total tokens of this run's usage events.
	tokens, toolCount int
	// model is the model reference as written and label the task label of a subagent;
	// done runs keep their final total and outcome.
	model, label string
	// prompt is the subagent's full task text, kept apart from the capped log.
	prompt       string
	done, failed bool
	total        time.Duration
	log          activityLog
}

func (s *runState) setPhase(phase string, now time.Time) {
	if s.phase != phase {
		s.phase, s.since = phase, now
	}
}

// Reducer turns agent events into scrollback lines and live status lines. It holds the
// runs of the current turn (finished subagents stay until the next turn), the state of
// the primary agent's current message and the terminal width, so its cost does not grow
// with the conversation.
type Reducer struct {
	clock func() time.Time
	// width wraps committed text; 0 until the terminal size is known, which leaves it unwrapped.
	width int
	// lightBg selects the light user message background; dark until the terminal says otherwise.
	lightBg bool
	// noColor drops the user message block, whose padding would only be trailing blanks.
	noColor   bool
	runs      []*runState
	tail      lineBuffer
	msg       message
	last      blockKind
	turnStart time.Time
	// turn holds what the whole turn consumed, across the primary and all subagents.
	turn turnTotals
	// primaryDone marks the window between the primary's finish event and the end of the turn.
	primaryDone bool
	// started holds the agent call ids whose subagent run started, so a failed call that
	// started none still leaves its error line.
	started map[string]bool
	// meter outlives turns; only /clear resets its usage.
	meter Meter
}

func NewReducer(clock func() time.Time) *Reducer {
	return &Reducer{clock: clock, started: map[string]bool{}}
}

// StartTurn drops the runs and activity logs of the previous turn.
func (r *Reducer) StartTurn() {
	r.turnStart, r.primaryDone, r.turn, r.runs = r.clock(), false, turnTotals{}, nil
	r.last, r.msg = blockNone, message{}
	clear(r.started)
}

// Reset drops the runs of the last turn, for /clear.
func (r *Reducer) Reset() { r.runs = nil }

// Apply appends the lines the event completes to out. Start times come from the
// clock rather than the event so the live timers use one time source.
func (r *Reducer) Apply(ev agent.Event, out []string) []string {
	ev.Text, ev.Summary, ev.Tool, ev.Agent, ev.Model, ev.Label, ev.Profile = sanitize(ev.Text), sanitize(ev.Summary), sanitize(ev.Tool), sanitize(ev.Agent), sanitize(ev.Model), sanitize(ev.Label), sanitize(ev.Profile)
	ev.Prompt = sanitize(ev.Prompt)
	now := r.clock()
	primary := ev.ParentRunID == ""
	if ev.Kind == agent.EventWarning {
		return append(out, styleWarning.Render(warningPrefix+ev.Text))
	}
	run := r.find(ev.RunID)
	if run == nil {
		// Also covers a missing run_started event.
		run = &runState{id: ev.RunID, parent: ev.ParentRunID, agent: ev.Agent, phase: phaseWaiting, since: now, start: now}
		if primary {
			// The primary has been waiting since the turn began, so neither timer may restart.
			run.since, run.start = r.turnStart, r.turnStart
		}
		r.runs = append(r.runs, run)
	}
	switch ev.Kind {
	case agent.EventRunStarted:
		run.model, run.label, run.prompt = ev.Model, ev.Label, ev.Prompt
		if !primary && ev.CallID != "" {
			r.started[ev.CallID] = true
		}
		if primary {
			r.meter.Model, r.meter.Window, r.meter.Profile = ev.Model, ev.ContextWindow, ev.Profile
		}
	case agent.EventWaiting:
		// Emitted once per provider request, with or without a usage report.
		r.turn.requests++
		if primary {
			out = r.endMessage(out)
		} else {
			run.log.flushPartial()
		}
		run.setPhase(phaseWaiting, now)
	case agent.EventStreamingStarted:
		run.setPhase(phaseResponding, now)
	case agent.EventReasoningDelta:
		run.setPhase(phaseThinking, now)
	case agent.EventTextDelta:
		run.setPhase(phaseResponding, now)
		if primary {
			out = r.commitText(r.tail.add(ev.Text, nil), out)
		} else {
			run.log.addText(ev.Text)
		}
	case agent.EventToolStarted:
		if primary {
			out = r.endMessage(out)
		}
		run.tools = append(run.tools, toolCall{id: ev.CallID, name: ev.Tool, summary: ev.Summary, start: now})
		run.setPhase(phaseTools, now)
	case agent.EventToolFinished:
		for i, t := range run.tools {
			if t.id == ev.CallID {
				run.tools = append(run.tools[:i], run.tools[i+1:]...)
				break
			}
		}
		run.toolCount++
		out = r.toolFinishedLine(run, ev, out)
	case agent.EventUsage:
		if primary {
			r.meter.Usage = ev.Usage
		}
		if ev.Usage != nil {
			run.tokens += ev.Usage.TotalTokens
			r.turn.usages++
			r.turn.prompt += ev.Usage.PromptTokens
			r.turn.completion += ev.Usage.CompletionTokens
		}
	case agent.EventRunFinished:
		out = r.finishRun(run, ev, out)
	case agent.EventUserMessage, agent.EventInterrupted:
		out = r.inbound(ev, out)
	}
	return out
}

// toolFinishedLine commits the primary's tool line or logs a subagent's. An agent call
// whose run started prints its own finish line; one that failed before that would leave nothing.
func (r *Reducer) toolFinishedLine(run *runState, ev agent.Event, out []string) []string {
	switch {
	case run.parent != "":
		run.log.addLine(toolLine(ev))
	case ev.Tool != tool.AgentName:
		out = r.blockLine(toolLine(ev), out)
	default:
		if ev.IsError && !r.started[ev.CallID] {
			out = r.blockLine(toolLine(ev), out)
		}
		delete(r.started, ev.CallID)
	}
	return out
}

// finishRun removes the primary, whose text is committed, and keeps a subagent for the
// list and its activity log, committing one line for it.
func (r *Reducer) finishRun(run *runState, ev agent.Event, out []string) []string {
	if run.parent == "" {
		r.remove(run.id)
		r.primaryDone = true
		return r.endMessage(out)
	}
	run.log.flushPartial()
	run.done, run.failed, run.tools, run.total = true, ev.IsError, nil, eventTime(ev)
	return r.blockLine(r.finishLine(run), out)
}

// EndTurn commits what is left of the turn and clears the status area, also for
// runs whose finish event never arrived. The summary is returned separately so the
// caller can style it.
func (r *Reducer) EndTurn(err error) (lines []string, summary string) {
	lines = r.endMessage(nil)
	switch {
	case errors.Is(err, context.Canceled):
		lines = append(lines, cancelledLine)
	case err != nil:
		lines = append(lines, styleError.Render(errorLinePrefix+sanitize(err.Error())))
	}
	// Runs without a finish event are dropped; finished subagents stay for the list.
	r.runs = slices.DeleteFunc(r.runs, func(run *runState) bool { return !run.done })
	return lines, r.turnSummary()
}

func (r *Reducer) turnSummary() string {
	parts := []string{formatDuration(r.clock().Sub(r.turnStart))}
	if r.turn.requests > 1 {
		parts = append(parts, strconv.Itoa(r.turn.requests)+requestsUnit)
	}
	if r.turn.usages > 0 {
		parts = append(parts, compactCount(r.turn.prompt)+inTokensUnit, compactCount(r.turn.completion)+outTokensUnit)
	}
	return strings.Join(parts, separator)
}

// Tail is the unfinished last line of the primary agent's text.
func (r *Reducer) Tail() string {
	return r.tail.partial.String()
}

func (r *Reducer) find(id string) *runState {
	if id == "" {
		return nil
	}
	for _, run := range r.runs {
		if run.id == id {
			return run
		}
	}
	return nil
}

func (r *Reducer) remove(id string) {
	for i, run := range r.runs {
		if run.id == id {
			r.runs = append(r.runs[:i], r.runs[i+1:]...)
			return
		}
	}
}

// finishLine is the one line a finished subagent leaves in the scrollback, indented per nesting level.
func (r *Reducer) finishLine(run *runState) string {
	unit := toolsUnit
	if run.toolCount == 1 {
		unit = toolUnit
	}
	marker := markerDone
	if run.failed {
		marker = markerFailed
	}
	var rest strings.Builder
	for _, part := range []string{run.label, formatDuration(run.total), compactCount(run.tokens) + tokensLabel, strconv.Itoa(run.toolCount) + unit} {
		if part != "" {
			rest.WriteString(separator + part)
		}
	}
	return strings.Repeat(indent, r.depth(run)) + dim.Render(marker+" ") + styleAccent.Render(run.agent) + faintLine(rest.String(), run.failed)
}

// depth counts the subagent ancestors of a run; a child of the primary has none.
func (r *Reducer) depth(run *runState) int {
	d := 0
	for p := r.find(run.parent); p != nil && p.parent != ""; p = r.find(p.parent) {
		d++
	}
	return d
}

func toolLine(ev agent.Event) string {
	return faintLine(toolHead(ev.Tool, ev.Summary)+" "+formatDuration(eventTime(ev)), ev.IsError)
}

// toolHead keeps a model-chosen tool name to one short line so it cannot forge a separator or marker.
func toolHead(name, summary string) string {
	name = ansi.Truncate(strings.Join(strings.Fields(name), " "), toolNameMaxWidth, "")
	return fmt.Sprintf("[%s] %s", name, summary)
}

func eventTime(ev agent.Event) time.Duration {
	if ev.DurationMS == nil {
		return 0
	}
	return time.Duration(*ev.DurationMS) * time.Millisecond
}

// formatDuration truncates rather than rounds so 59.96s never shows as 60.0s.
func formatDuration(d time.Duration) string {
	d = max(d, 0)
	if d < time.Minute {
		tenths := int64(d / tenth)
		return fmt.Sprintf("%d.%ds", tenths/10, tenths%10)
	}
	return fmt.Sprintf("%dm%02ds", int64(d/time.Minute), int64(d%time.Minute/time.Second))
}
