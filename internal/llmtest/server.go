// Package llmtest is an in-process fake Chat Completions and Responses server for tests.
package llmtest

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/llm"
)

// Handler serves one scripted response.
type Handler func(w http.ResponseWriter, r *http.Request)

// Request is a recorded request body. A message sent as a parts array is recorded with
// its text parts joined by newlines in Content, its images decoded into Images, and
// the parts themselves in Parts at the same index (nil for a plain string content).
type Request struct {
	Model           string              `json:"model"`
	Messages        []llm.Message       `json:"messages"`
	Parts           [][]llm.ContentPart `json:"-"`
	Tools           []llm.ToolDef       `json:"tools"`
	Stream          bool                `json:"stream"`
	StreamOptions   map[string]bool     `json:"stream_options"`
	ReasoningEffort *string             `json:"reasoning_effort"`
	Header          http.Header         `json:"-"`
	Path            string              `json:"-"`
	// Keys are the top-level JSON keys of the body, to tell an omitted field from an empty one.
	Keys map[string]json.RawMessage `json:"-"`
}

type Server struct {
	*httptest.Server
	t        testing.TB
	mu       sync.Mutex
	script   []Handler
	routes   []*route
	requests []Request
}

// Match selects requests for a route.
type Match func(Request) bool

type route struct {
	match  Match
	script []Handler
}

// barrierTimeout bounds a barrier wait so a test that never reaches it fails instead of hanging.
const barrierTimeout = 10 * time.Second

func New(t testing.TB, script ...Handler) *Server {
	s := &Server{t: t, script: script}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Close)
	return s
}

func (s *Server) Enqueue(h ...Handler) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.script = append(s.script, h...)
}

// Route gives requests that match their own script, so parallel requests get
// deterministic answers. Routes are tried in the order they were added, before the
// default script.
func (s *Server) Route(m Match, h ...Handler) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.routes = append(s.routes, &route{match: m, script: h})
}

// ByModel matches requests for the given model id.
func ByModel(model string) Match {
	return func(r Request) bool { return r.Model == model }
}

// ByLastMessage matches requests whose last message contains sub.
func ByLastMessage(sub string) Match {
	return func(r Request) bool {
		return len(r.Messages) > 0 && strings.Contains(r.Messages[len(r.Messages)-1].Content, sub)
	}
}

// Barrier holds n handlers until all n requests have arrived, proving they were in flight together.
type Barrier struct {
	t       testing.TB
	mu      sync.Mutex
	waiting int
	release chan struct{}
}

func NewBarrier(t testing.TB, n int) *Barrier {
	return &Barrier{t: t, waiting: n, release: make(chan struct{})}
}

func (b *Barrier) Hold(h Handler) Handler {
	return func(w http.ResponseWriter, r *http.Request) {
		b.mu.Lock()
		if b.waiting--; b.waiting == 0 {
			close(b.release)
		}
		b.mu.Unlock()
		select {
		case <-b.release:
			h(w, r)
		case <-r.Context().Done():
		case <-time.After(barrierTimeout):
			b.t.Errorf("llmtest: barrier not reached within %s", barrierTimeout)
			http.Error(w, "barrier timeout", http.StatusInternalServerError)
		}
	}
}

func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Request(nil), s.requests...)
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	req, err := decodeRequest(body)
	if err != nil {
		s.t.Errorf("llmtest: bad request body: %v", err)
	}
	req.Header = r.Header.Clone()
	req.Path = r.URL.Path
	s.mu.Lock()
	s.requests = append(s.requests, req)
	script := &s.script
	for _, rt := range s.routes {
		if rt.match(req) {
			script = &rt.script
			break
		}
	}
	var h Handler
	if len(*script) > 0 {
		h, *script = (*script)[0], (*script)[1:]
	}
	s.mu.Unlock()
	if h == nil {
		s.t.Errorf("llmtest: no scripted response for request %d", len(s.Requests()))
		http.Error(w, "no scripted response", http.StatusInternalServerError)
		return
	}
	h(w, r)
}

// Raw writes body verbatim as an event stream.
func Raw(body string) Handler {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, body)
	}
}

// SSE writes each chunk as a data event, flushing between them, then [DONE].
func SSE(chunks ...string) Handler {
	return Raw(Events(chunks...) + "data: [DONE]\n\n")
}

func Events(chunks ...string) string {
	var b strings.Builder
	for _, c := range chunks {
		fmt.Fprintf(&b, "data: %s\n\n", c)
	}
	return b.String()
}

// WithHeaders sets response headers before h answers.
func WithHeaders(header map[string]string, h Handler) Handler {
	return func(w http.ResponseWriter, r *http.Request) {
		for k, v := range header {
			w.Header().Set(k, v)
		}
		h(w, r)
	}
}

func Status(code int, header map[string]string, body string) Handler {
	return func(w http.ResponseWriter, _ *http.Request) {
		for k, v := range header {
			w.Header().Set(k, v)
		}
		w.WriteHeader(code)
		_, _ = io.WriteString(w, body)
	}
}

func Text(s string) string {
	return delta(map[string]any{"content": s})
}

func Reasoning(field, s string) string {
	return delta(map[string]any{field: s})
}

func Finish(reason string) string {
	return mustJSON(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": reason}}})
}

func Usage(prompt, completion int) string {
	return mustJSON(map[string]any{"choices": []any{}, "usage": llm.Usage{PromptTokens: prompt, CompletionTokens: completion, TotalTokens: prompt + completion}})
}

// ToolCall builds a tool call delta; index < 0 omits the index and empty id or name omits them.
func ToolCall(index int, id, name, args string) string {
	call := map[string]any{"function": map[string]any{"arguments": args}}
	if index >= 0 {
		call["index"] = index
	}
	if id != "" {
		call["id"] = id
		call["type"] = llm.ToolTypeFunction
	}
	if name != "" {
		call["function"].(map[string]any)["name"] = name
	}
	return delta(map[string]any{"tool_calls": []any{call}})
}

// ToolReply is a whole response making the given tool calls, one complete call per chunk.
func ToolReply(calls ...llm.ToolCall) Handler {
	chunks := make([]string, 0, len(calls)+1)
	for i, c := range calls {
		chunks = append(chunks, ToolCall(i, c.ID, c.Function.Name, c.Function.Arguments))
	}
	return SSE(append(chunks, Finish(llm.FinishToolCalls))...)
}

// TextReply is a whole plain text response.
func TextReply(s string) Handler {
	return SSE(Text(s), Finish(llm.FinishStop))
}

func Call(id, name, args string) llm.ToolCall {
	return llm.ToolCall{ID: id, Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: name, Arguments: args}}
}

func delta(d map[string]any) string {
	return mustJSON(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": d, "finish_reason": nil}}})
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}
