// Package llm is a streaming client for the Chat Completions and Responses APIs on net/http.
package llm

import (
	"context"
	"encoding/json"
	"time"
)

const (
	// ProtocolChatCompletions is the zero value, so endpoints that never set a protocol keep it.
	ProtocolChatCompletions = ""
	ProtocolResponses       = "responses"
)

const (
	RoleSystem    = "system"
	RoleUser      = "user"
	RoleAssistant = "assistant"
	RoleTool      = "tool"

	ToolTypeFunction = "function"

	FinishStop      = "stop"
	FinishLength    = "length"
	FinishToolCalls = "tool_calls"
)

type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	// Images are in memory only: no JSON encoding includes them, so they never reach a
	// session file; the request builder sends them (see wireMessages).
	Images []Image `json:"-"`
	// Synthetic marks a user message the loop adds (tool images, the review gate's nudge);
	// it is not the user's own text and WithoutImages removes it.
	Synthetic bool `json:"-"`
	// Reasoning holds the Responses API reasoning items of an assistant message, as
	// received without their ids. Memory only, like Images: encrypted reasoning never
	// reaches a session file.
	Reasoning []json.RawMessage `json:"-"`
	// Time is when the message entered the conversation, zero when unknown. This type is
	// what providers receive, so only internal/session encodes it.
	Time time.Time `json:"-"`
}

type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function FunctionCall `json:"function"`
}

type FunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type ToolDef struct {
	Type     string      `json:"type"`
	Function FunctionDef `json:"function"`
}

type FunctionDef struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// Endpoint is a resolved provider: where to send requests and how to authenticate.
type Endpoint struct {
	BaseURL string
	APIKey  string
	Headers map[string]string
	// Protocol selects the wire protocol: ProtocolChatCompletions or ProtocolResponses.
	Protocol string
	// Auth, when set, replaces APIKey with a token fetched for every HTTP attempt.
	Auth Auth
}

// Auth hands out bearer tokens of a signed-in provider. ForceRefresh is called after
// the provider refused rejected with HTTP 401.
type Auth interface {
	Token(ctx context.Context) (string, error)
	ForceRefresh(ctx context.Context, rejected string) (string, error)
}

type Request struct {
	Endpoint    Endpoint
	Model       string
	Messages    []Message
	Tools       []ToolDef
	Effort      string
	IdleTimeout time.Duration
}

type Response struct {
	Message      Message
	FinishReason string
	Usage        *Usage
}

type DeltaKind int

const (
	DeltaFirstByte DeltaKind = iota
	DeltaText
	DeltaReasoning
	// DeltaPlanUsage carries the plan usage windows a response reported in Windows; it
	// comes before the body and also for an error response.
	DeltaPlanUsage
)

type Delta struct {
	Kind    DeltaKind
	Text    string
	Windows []PlanWindow
}
