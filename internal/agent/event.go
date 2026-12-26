package agent

import (
	"time"

	"github.com/agentnative-labs/agent-cli/internal/llm"
)

type EventKind string

const (
	EventRunStarted       EventKind = "run_started"
	EventWaiting          EventKind = "waiting"
	EventStreamingStarted EventKind = "streaming_started"
	EventTextDelta        EventKind = "text_delta"
	EventReasoningDelta   EventKind = "reasoning_delta"
	EventToolStarted      EventKind = "tool_started"
	EventToolFinished     EventKind = "tool_finished"
	EventUsage            EventKind = "usage"
	EventRunFinished      EventKind = "run_finished"
	// EventWarning carries a load problem in Text, such as a config that no longer parses.
	EventWarning EventKind = "warning"
	// EventUserMessage reports an inbox item appended to the conversation during a turn:
	// Text as shown, Summary of its attachments, Source.
	EventUserMessage EventKind = "user_message"
	// EventInterrupted reports a model request cancelled by an interrupt; its partial reply was dropped.
	EventInterrupted EventKind = "interrupted"
	// EventPlanUsage reports the subscription plan usage windows (Windows) that Provider
	// sent with a response; only the windows it names changed.
	EventPlanUsage EventKind = "plan_usage"
)

type Event struct {
	Kind        EventKind `json:"kind"`
	RunID       string    `json:"run_id"`
	ParentRunID string    `json:"parent_run_id,omitempty"`
	Agent       string    `json:"agent"`
	Time        time.Time `json:"time"`
	Text        string    `json:"text,omitempty"`
	CallID      string    `json:"call_id,omitempty"`
	Tool        string    `json:"tool,omitempty"`
	Summary     string    `json:"summary,omitempty"`
	// DurationMS is a pointer so a duration of 0 is still encoded on the events that carry it.
	DurationMS *int64     `json:"duration_ms,omitempty"`
	IsError    bool       `json:"is_error,omitempty"`
	Error      string     `json:"error,omitempty"`
	Usage      *llm.Usage `json:"usage,omitempty"`
	// Model and ContextWindow are set on run_started: the model reference as written
	// and its configured context window, 0 when unknown.
	Model         string `json:"model,omitempty"`
	ContextWindow int    `json:"context_window,omitempty"`
	// Profile is the active profile on run_started; empty when none is active.
	Profile string `json:"profile,omitempty"`
	// Label is a subagent run's task label, set on its run_started.
	Label string `json:"label,omitempty"`
	// Prompt is the full task text of a subagent run, set on its run_started.
	Prompt string `json:"prompt,omitempty"`
	// Source is where a user_message came from, such as InboxFromUser.
	Source string `json:"source,omitempty"`
	// Provider is the config name of the provider of the run's model, set on run_started
	// (when the model resolves) and on plan_usage.
	Provider string `json:"provider,omitempty"`
	// Windows are plan_usage's windows.
	Windows []llm.PlanWindow `json:"windows,omitempty"`
}

// Sink receives events; it is called from many goroutines and must be safe for that.
type Sink func(Event)
