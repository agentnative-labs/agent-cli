package claudecode

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/llm"
)

// TestedVersion is the Claude Code version this bridge was verified against.
const TestedVersion = "2.1.353"

const (
	lineSystem      = "system"
	lineStreamEvent = "stream_event"
	lineUser        = "user"
	lineRateLimit   = "rate_limit_event"
	lineResult      = "result"
	lineAssistant   = "assistant"
	// lineLifecycle and lineControlResponse appear only in interactive runs.
	lineLifecycle       = "command_lifecycle"
	lineControlResponse = "control_response"
	subtypeInit         = "init"
	subtypeSuccess      = "success"
	subtypeMaxTurns     = "error_max_turns"
	// subtypeDuringExecution is also the result of a turn an interrupt ended.
	subtypeDuringExecution = "error_during_execution"
	// resumeNotFound is the startup_failure_reason of a --resume whose session does not
	// exist for the working directory; the result then has no init line before it.
	resumeNotFound = "resume_target_not_found"

	apiMessageStart      = "message_start"
	apiContentBlockStart = "content_block_start"
	apiContentBlockDelta = "content_block_delta"
	apiMessageDelta      = "message_delta"
	apiMessageStop       = "message_stop"
	deltaText            = "text_delta"
	deltaThinking        = "thinking_delta"
	blockToolUse         = "tool_use"
	blockToolResult      = "tool_result"

	statusConnected  = "connected"
	statusMissing    = "missing"
	rateLimitAllowed = "allowed"
	// notLoggedInMarker is matched case-insensitively in an error result.
	notLoggedInMarker = "not logged in"
	versionSeparator  = "."
)

type EventKind int

const (
	// EventWaiting marks the start of one API request.
	EventWaiting EventKind = iota
	EventStreamingStarted
	EventTextDelta
	EventReasoningDelta
	EventUsage
	EventWarning
	// EventRateLimit is a warning that every claude process repeats; it carries the full text so the caller can show it only when it differs from the last one shown.
	EventRateLimit
	// EventReply carries the final text of one turn of an interactive run.
	EventReply
	// EventInterrupted marks a turn ended by a requested interrupt.
	EventInterrupted
	// EventPlanUsage carries the plan usage windows of a rate_limit_event in Windows.
	EventPlanUsage
)

type Event struct {
	Kind    EventKind
	Text    string
	Usage   *llm.Usage
	Windows []llm.PlanWindow
}

// Sink receives events from the goroutine that calls Run.
type Sink func(Event)

// ErrMaxTurns means Claude Code stopped at --max-turns without a final answer.
var ErrMaxTurns = errors.New("claude code reached the turn limit")

// ErrSessionNotFound means Claude Code has no session to resume under the given id.
var ErrSessionNotFound = errors.New("claude code session not found")

// NotLoggedInError is returned when Claude Code has no usable login.
type NotLoggedInError struct{}

func (NotLoggedInError) Error() string {
	return "Claude Code is not logged in: run `claude` in a terminal and sign in"
}

type tokens struct {
	Input         int `json:"input_tokens"`
	CacheCreation int `json:"cache_creation_input_tokens"`
	CacheRead     int `json:"cache_read_input_tokens"`
	Output        int `json:"output_tokens"`
}

type block struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	ToolUseID string `json:"tool_use_id"`
}

type apiEvent struct {
	Type    string `json:"type"`
	Message struct {
		Usage tokens `json:"usage"`
	} `json:"message"`
	ContentBlock block `json:"content_block"`
	Delta        struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		Thinking string `json:"thinking"`
	} `json:"delta"`
	Usage tokens `json:"usage"`
}

type streamLine struct {
	Type       string `json:"type"`
	Subtype    string `json:"subtype"`
	MCPServers []struct {
		Name   string `json:"name"`
		Status string `json:"status"`
	} `json:"mcp_servers"`
	Version string    `json:"claude_code_version"`
	Event   *apiEvent `json:"event"`
	// Message.Content is raw because user messages may carry a plain string.
	Message *struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
	// RateLimit is raw so its undocumented fields cannot fail the whole line.
	RateLimit      json.RawMessage `json:"rate_limit_info"`
	Result         string          `json:"result"`
	IsError        bool            `json:"is_error"`
	Errors         []string        `json:"errors"`
	StartupFailure string          `json:"startup_failure_reason"`
	// UUID and IsReplay mark a user line Claude Code hands to the model; CommandUUID and
	// State are a command_lifecycle line's.
	UUID        string `json:"uuid"`
	IsReplay    bool   `json:"isReplay"`
	CommandUUID string `json:"command_uuid"`
	State       string `json:"state"`
	// Response names the request a control_response answers and whether it succeeded.
	Response *struct {
		Subtype   string `json:"subtype"`
		RequestID string `json:"request_id"`
	} `json:"response"`
}

// parser turns stream-json lines into events. Usage comes from the raw API events:
// the assistant lines repeat a usage snapshot taken at message start once per block.
type parser struct {
	// ctx is the run's; Claude Code can still echo a tool result while it is being stopped.
	ctx    context.Context
	sink   Sink
	now    func() time.Time
	server string
	result *streamLine
	// connected means an init line reported the tool server connected.
	connected   bool
	onConnected func()

	prompt, output int
	streamed       bool
	// pending holds the current message's tool_use ids without a tool_result yet.
	pending  map[string]bool
	hasTools bool
	ended    bool
	// interrupting holds back waiting events: the cancelled calls' synthetic results start no request.
	interrupting bool
	// observe, set for interactive runs, sees every line after the parser has handled it.
	observe func(*streamLine)
}

// newParser makes pending ready, since a tool_use block may arrive before any message_start.
func newParser(ctx context.Context, sink Sink, onConnected func()) *parser {
	return &parser{ctx: ctx, sink: sink, now: time.Now, server: ServerName, onConnected: onConnected, pending: map[string]bool{}}
}

// read consumes stdout to EOF. Lines can be far longer than a Scanner allows,
// since tool results are echoed. A fatal problem stops reading and is returned.
func (p *parser) read(r *bufio.Reader) error {
	for {
		data, err := r.ReadBytes('\n')
		if len(data) > 0 {
			if ferr := p.handle(data); ferr != nil {
				return ferr
			}
		}
		if err != nil {
			return nil
		}
	}
}

func (p *parser) handle(data []byte) error {
	var l streamLine
	if json.Unmarshal(data, &l) != nil {
		return nil
	}
	switch l.Type {
	case lineSystem:
		if l.Subtype == subtypeInit {
			if err := p.init(l); err != nil {
				return err
			}
		}
	case lineStreamEvent:
		if l.Event != nil {
			p.apiEvent(*l.Event)
		}
	case lineUser:
		// A replayed user message is the user's text, not a tool result.
		if !l.IsReplay {
			p.toolResults(l)
		}
	case lineRateLimit:
		p.rateLimit(l.RateLimit)
	case lineResult:
		p.result = &l
	}
	if p.observe != nil {
		p.observe(&l)
	}
	return nil
}

// init fails the run unless the tool server connected: Claude Code would carry on without
// tools. An interactive run sees one init per turn; the version is checked once.
func (p *parser) init(l streamLine) error {
	status := statusMissing
	for _, s := range l.MCPServers {
		if s.Name == p.server {
			status = s.Status
		}
	}
	if status != statusConnected {
		return fmt.Errorf("claude code could not connect to agent-cli's tool server (status %s)", status)
	}
	if !p.connected && l.Version != "" && olderVersion(l.Version, TestedVersion) {
		p.sink(Event{Kind: EventWarning, Text: fmt.Sprintf("Claude Code %s is older than the tested version %s", l.Version, TestedVersion)})
	}
	p.onConnected()
	p.connected = true
	p.waiting()
	return nil
}

func (p *parser) waiting() {
	if p.ctx.Err() == nil && !p.interrupting {
		p.sink(Event{Kind: EventWaiting})
	}
}

func (p *parser) apiEvent(ev apiEvent) {
	switch ev.Type {
	case apiMessageStart:
		u := ev.Message.Usage
		p.prompt, p.output = u.Input+u.CacheCreation+u.CacheRead, 0
		p.streamed, p.ended, p.hasTools, p.pending = false, false, false, map[string]bool{}
	case apiContentBlockStart:
		if ev.ContentBlock.Type == blockToolUse {
			p.pending[ev.ContentBlock.ID], p.hasTools = true, true
		}
	case apiContentBlockDelta:
		if !p.streamed {
			p.streamed = true
			p.sink(Event{Kind: EventStreamingStarted})
		}
		switch ev.Delta.Type {
		case deltaText:
			p.sink(Event{Kind: EventTextDelta, Text: ev.Delta.Text})
		case deltaThinking:
			p.sink(Event{Kind: EventReasoningDelta, Text: ev.Delta.Thinking})
		}
	case apiMessageDelta:
		p.output = ev.Usage.Output
	case apiMessageStop:
		p.sink(Event{Kind: EventUsage, Usage: &llm.Usage{PromptTokens: p.prompt, CompletionTokens: p.output, TotalTokens: p.prompt + p.output}})
		p.ended = true
		p.nextRequest()
	}
}

func (p *parser) toolResults(l streamLine) {
	var blocks []block
	if l.Message == nil || json.Unmarshal(l.Message.Content, &blocks) != nil {
		return
	}
	for _, b := range blocks {
		if b.Type == blockToolResult {
			delete(p.pending, b.ToolUseID)
		}
	}
	p.nextRequest()
}

// nextRequest emits one waiting event once every tool_use of the finished message
// has its result, which is when Claude Code sends the next request.
func (p *parser) nextRequest() {
	if p.ended && p.hasTools && len(p.pending) == 0 {
		p.hasTools = false
		p.waiting()
	}
}

func (l *streamLine) outcome() (string, error) {
	if l.Subtype == subtypeMaxTurns {
		return "", ErrMaxTurns
	}
	if !l.IsError {
		return l.Result, nil
	}
	msg := l.Result
	if msg == "" {
		msg = strings.Join(l.Errors, "; ")
	}
	if strings.Contains(strings.ToLower(msg), notLoggedInMarker) {
		return "", NotLoggedInError{}
	}
	if l.StartupFailure == resumeNotFound {
		return "", fmt.Errorf("%w: %s", ErrSessionNotFound, msg)
	}
	if msg == "" {
		msg = l.Subtype
	}
	return "", fmt.Errorf("claude code: %s", msg)
}

func resetTime(unix int64) string {
	if unix == 0 {
		return "an unknown time"
	}
	return time.Unix(unix, 0).Format(time.RFC3339)
}

// olderVersion compares dotted numeric versions; a missing part counts as 0.
func olderVersion(v, than string) bool {
	a, b := strings.Split(v, versionSeparator), strings.Split(than, versionSeparator)
	for i := range max(len(a), len(b)) {
		x, y := versionPart(a, i), versionPart(b, i)
		if x != y {
			return x < y
		}
	}
	return false
}

func versionPart(parts []string, i int) int {
	if i >= len(parts) {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimFunc(parts[i], func(r rune) bool { return r < '0' || r > '9' }))
	return n
}
