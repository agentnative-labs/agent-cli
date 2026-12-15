// Package mcp is a minimal MCP server over streamable HTTP that offers agent-cli's
// tools to one bridged agent run. It answers plain JSON, never SSE.
package mcp

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"sync"
)

const (
	protocolVersion = "2025-11-25"
	serverName      = "agent-cli"
	serverVersion   = "1"

	listenNetwork = "tcp"
	listenAddr    = "127.0.0.1:0"
	// endpointPath is the one endpoint the server answers on.
	endpointPath = "/mcp"

	headerAuthorization = "Authorization"
	headerOrigin        = "Origin"
	headerContentType   = "Content-Type"
	headerAllow         = "Allow"
	jsonNull            = "null"
	contentTypeJSON     = "application/json"
	bearerPrefix        = "Bearer "
	jsonRPCVersion      = "2.0"
	contentBlockText    = "text"
	contentBlockImage   = "image"
	imageFieldData      = "data"
	imageFieldMIME      = "mimeType"
	emptyArguments      = "{}"
	// panicFormat matches the wording tool.Registry.Run uses for a panicking tool.
	panicFormat = "tool %s panicked: %v"

	// maxBodyBytes bounds one request body; tool arguments are far smaller.
	maxBodyBytes = 16 << 20

	methodInitialize = "initialize"
	methodCancelled  = "notifications/cancelled"
	methodToolsList  = "tools/list"
	methodToolsCall  = "tools/call"
	methodPing       = "ping"

	codeParseError     = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
)

// Tool is one tool offered to the client.
type Tool struct {
	Name        string
	Description string
	InputSchema json.RawMessage
	// ReadOnly becomes annotations.readOnlyHint. Claude Code runs the calls of one
	// assistant message concurrently only for tools with this hint, so it is used
	// purely as that concurrency switch, not as a statement about side effects.
	ReadOnly bool
}

type Result struct {
	Text    string
	IsError bool
	// Image, when set, is sent as an image content block after the text block.
	Image *Image
}

type Image struct {
	MIME string
	Data []byte
}

// Handler executes one tools/call; ctx ends when the call is cancelled, the client
// disconnects or the server shuts down.
type Handler func(ctx context.Context, name string, args json.RawMessage) Result

type Server struct {
	URL   string
	Token string

	tools   []Tool
	call    Handler
	http    *http.Server
	base    context.Context
	cancel  context.CancelFunc
	mu      sync.Mutex
	closed  bool
	calls   sync.WaitGroup
	running map[string]context.CancelFunc
}

// Start listens on a random loopback port. Calls run with contexts derived from ctx.
func Start(ctx context.Context, tools []Tool, call Handler) (*Server, error) {
	ln, err := net.Listen(listenNetwork, listenAddr)
	if err != nil {
		return nil, fmt.Errorf("mcp listen: %w", err)
	}
	s := &Server{
		URL:     "http://" + ln.Addr().String() + endpointPath,
		Token:   rand.Text(),
		tools:   tools,
		call:    call,
		running: map[string]context.CancelFunc{},
	}
	s.base, s.cancel = context.WithCancel(ctx)
	mux := http.NewServeMux()
	mux.HandleFunc(endpointPath, s.serve)
	// Anything net/http logs would land on stderr, under the TUI.
	s.http = &http.Server{Handler: mux, ErrorLog: log.New(io.Discard, "", 0)}
	go func() { _ = s.http.Serve(ln) }()
	return s, nil
}

// Shutdown cancels in-flight calls and returns once their handlers have returned.
func (s *Server) Shutdown() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.cancel()
	_ = s.http.Close()
	s.calls.Wait()
}

// CancelCalls cancels every call in flight; later calls run as usual.
func (s *Server) CancelCalls() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, cancel := range s.running {
		cancel()
	}
}

// AuthHeader returns the header a client must send with every request.
func (s *Server) AuthHeader() map[string]string {
	return map[string]string{headerAuthorization: bearerPrefix + s.Token}
}

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	// Browsers always send Origin; nothing but the bridged CLI may reach this server.
	if r.Header.Get(headerOrigin) != "" {
		http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
		return
	}
	want := []byte(bearerPrefix + s.Token)
	if subtle.ConstantTimeCompare([]byte(r.Header.Get(headerAuthorization)), want) != 1 {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set(headerAllow, http.MethodPost)
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes))
	var req request
	if err == nil {
		err = json.Unmarshal(body, &req)
	}
	if err != nil {
		writeJSON(w, response{JSONRPC: jsonRPCVersion, ID: json.RawMessage(jsonNull), Error: &rpcError{codeParseError, err.Error()}})
		return
	}
	if len(req.ID) == 0 {
		if req.Method == methodCancelled {
			s.cancelCall(req.Params)
		}
		w.WriteHeader(http.StatusAccepted)
		return
	}
	resp := response{JSONRPC: jsonRPCVersion, ID: req.ID}
	switch req.Method {
	case methodInitialize:
		resp.Result = map[string]any{
			"protocolVersion": protocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]string{"name": serverName, "version": serverVersion},
		}
	case methodPing:
		resp.Result = map[string]any{}
	case methodToolsList:
		resp.Result = s.list()
	case methodToolsCall:
		resp.Result, resp.Error = s.toolsCall(r.Context(), req)
	default:
		resp.Error = &rpcError{codeMethodNotFound, "method not found: " + req.Method}
	}
	writeJSON(w, resp)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set(headerContentType, contentTypeJSON)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) list() map[string]any {
	tools := make([]map[string]any, 0, len(s.tools))
	for _, t := range s.tools {
		tools = append(tools, map[string]any{
			"name":        t.Name,
			"description": t.Description,
			"inputSchema": t.InputSchema,
			"annotations": map[string]bool{"readOnlyHint": t.ReadOnly},
		})
	}
	return map[string]any{"tools": tools}
}

type callParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

func (s *Server) toolsCall(reqCtx context.Context, req request) (any, *rpcError) {
	var p callParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" {
		return nil, &rpcError{codeInvalidParams, "tools/call needs a tool name"}
	}
	if len(p.Arguments) == 0 {
		p.Arguments = json.RawMessage(emptyArguments)
	}
	key := idKey(req.ID)
	ctx, cancel := context.WithCancel(s.base)
	defer cancel()
	stop := context.AfterFunc(reqCtx, cancel)
	defer stop()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, &rpcError{codeInvalidRequest, "server is shutting down"}
	}
	s.calls.Add(1)
	s.running[key] = cancel
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.running, key)
		s.mu.Unlock()
		s.calls.Done()
	}()
	res := s.safeCall(ctx, p)
	content := []map[string]string{{"type": contentBlockText, "text": res.Text}}
	if res.Image != nil {
		content = append(content, map[string]string{"type": contentBlockImage, imageFieldData: base64.StdEncoding.EncodeToString(res.Image.Data), imageFieldMIME: res.Image.MIME})
	}
	return map[string]any{"content": content, "isError": res.IsError}, nil
}

// safeCall turns a panic in the handler into an error result, as the agent loop does.
func (s *Server) safeCall(ctx context.Context, p callParams) (res Result) {
	defer func() {
		if v := recover(); v != nil {
			res = Result{Text: fmt.Sprintf(panicFormat, p.Name, v), IsError: true}
		}
	}()
	return s.call(ctx, p.Name, p.Arguments)
}

func (s *Server) cancelCall(params json.RawMessage) {
	var p struct {
		RequestID json.RawMessage `json:"requestId"`
	}
	if json.Unmarshal(params, &p) != nil {
		return
	}
	s.mu.Lock()
	cancel := s.running[idKey(p.RequestID)]
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// idKey compacts a JSON-RPC id so the same id matches however it was spaced.
func idKey(id json.RawMessage) string {
	var b bytes.Buffer
	if err := json.Compact(&b, id); err != nil {
		return string(id)
	}
	return b.String()
}
