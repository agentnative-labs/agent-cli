package tui

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/semiherdogan/agent-cli/internal/agent"
)

const (
	phaseWaiting   = "waiting for provider"
	phaseThinking  = "thinking"
	phaseStreaming = "streaming"
	phaseTools     = "running tools"

	errorMarker     = " (error)"
	finishedLabel   = "finished"
	cancelledLine   = "cancelled"
	errorLinePrefix = "error: "
	toolLabelSep    = ": "
	tenth           = 100 * time.Millisecond

	summarySep    = " · "
	requestsUnit  = " requests"
	inTokensUnit  = " in"
	outTokensUnit = " out"
)

type toolCall struct {
	id, name, summary string
	start             time.Time
}

func (t toolCall) label() string {
	if t.summary == "" {
		return t.name
	}
	return t.name + toolLabelSep + t.summary
}

type turnTotals struct {
	requests, usages, prompt, completion int
}

type runState struct {
	id, parent, agent string
	phase             string
	since, start      time.Time
	tools             []toolCall
	// tokens sums the total tokens of this run's usage events.
	tokens int
}

func (s *runState) setPhase(phase string, now time.Time) {
	if s.phase != phase {
		s.phase, s.since = phase, now
	}
}

// Reducer turns agent events into scrollback lines and live status lines. It holds
// only the active runs and the unfinished line of the primary agent's text, so its
// cost does not grow with the conversation.
type Reducer struct {
	clock     func() time.Time
	runs      []*runState
	tail      strings.Builder
	turnStart time.Time
	// turn holds what the whole turn consumed, across the primary and all subagents.
	turn turnTotals
	// primaryDone marks the window between the primary's finish event and the end of the turn.
	primaryDone bool
	// meter outlives turns; only /clear resets its usage.
	meter Meter
}

func NewReducer(clock func() time.Time) *Reducer {
	return &Reducer{clock: clock}
}

func (r *Reducer) StartTurn() {
	r.turnStart, r.primaryDone, r.turn = r.clock(), false, turnTotals{}
}

// Apply appends the lines the event completes to out. Start times come from the
// clock rather than the event so the live timers use one time source.
func (r *Reducer) Apply(ev agent.Event, out []string) []string {
	ev.Text, ev.Summary, ev.Tool, ev.Agent, ev.Model = sanitize(ev.Text), sanitize(ev.Summary), sanitize(ev.Tool), sanitize(ev.Agent), sanitize(ev.Model)
	now := r.clock()
	primary := ev.ParentRunID == ""
	if ev.Kind == agent.EventWarning {
		return append(out, warningPrefix+ev.Text)
	}
	run := r.find(ev.RunID)
	if run == nil && ev.Kind != agent.EventRunFinished {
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
		if primary {
			r.meter.Model, r.meter.Window = ev.Model, ev.ContextWindow
		}
	case agent.EventWaiting:
		// Emitted once per provider request, with or without a usage report.
		r.turn.requests++
		if primary {
			out = r.flushTail(out)
		}
		run.setPhase(phaseWaiting, now)
	case agent.EventStreamingStarted:
		run.setPhase(phaseStreaming, now)
	case agent.EventReasoningDelta:
		run.setPhase(phaseThinking, now)
	case agent.EventTextDelta:
		run.setPhase(phaseStreaming, now)
		if primary {
			out = r.appendText(ev.Text, out)
		}
	case agent.EventToolStarted:
		if primary {
			out = r.flushTail(out)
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
		out = append(out, toolLine(ev, primary))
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
		r.remove(ev.RunID)
		if primary {
			r.primaryDone = true
			out = r.flushTail(out)
		} else {
			out = append(out, r.finishLine(ev))
		}
	}
	return out
}

// EndTurn commits what is left of the turn and clears the status area, also for
// runs whose finish event never arrived. The summary is returned separately so the
// caller can style it.
func (r *Reducer) EndTurn(err error) (lines []string, summary string) {
	lines = r.flushTail(nil)
	switch {
	case errors.Is(err, context.Canceled):
		lines = append(lines, cancelledLine)
	case err != nil:
		lines = append(lines, errorLinePrefix+sanitize(err.Error()))
	}
	r.runs = nil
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
	return strings.Join(parts, summarySep)
}

// Tail is the unfinished last line of the primary agent's text.
func (r *Reducer) Tail() string {
	return r.tail.String()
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

// appendText commits every completed line and keeps the partial last line in the tail.
func (r *Reducer) appendText(text string, out []string) []string {
	for {
		line, rest, found := strings.Cut(text, "\n")
		r.tail.WriteString(line)
		if !found {
			return out
		}
		out = append(out, r.tail.String())
		r.tail.Reset()
		text = rest
	}
}

func (r *Reducer) flushTail(out []string) []string {
	if r.tail.Len() == 0 {
		return out
	}
	out = append(out, r.tail.String())
	r.tail.Reset()
	return out
}

func (r *Reducer) finishLine(ev agent.Event) string {
	return ev.Agent + " " + finishedLabel + " " + eventDuration(ev) + errorSuffix(ev)
}

func toolLine(ev agent.Event, primary bool) string {
	who := ""
	if !primary {
		who = ev.Agent + " "
	}
	return fmt.Sprintf("%s[%s] %s %s%s", who, ev.Tool, ev.Summary, eventDuration(ev), errorSuffix(ev))
}

func eventDuration(ev agent.Event) string {
	if ev.DurationMS == nil {
		return formatDuration(0)
	}
	return formatDuration(time.Duration(*ev.DurationMS) * time.Millisecond)
}

func errorSuffix(ev agent.Event) string {
	if ev.IsError {
		return errorMarker
	}
	return ""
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
