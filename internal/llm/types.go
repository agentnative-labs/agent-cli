// Package llm is a streaming Chat Completions client on net/http.
package llm

import (
	"encoding/json"
	"time"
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
	// Synthetic marks the user message the loop adds to carry tool images; it is not
	// the user's own text and WithoutImages removes it.
	Synthetic bool `json:"-"`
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
)

type Delta struct {
	Kind DeltaKind
	Text string
}
