package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const waitLimit = 5 * time.Second

type rpcReply struct {
	ID     json.RawMessage `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *rpcError       `json:"error"`
}

func start(t *testing.T, call Handler) *Server {
	t.Helper()
	tools := []Tool{
		{Name: "read", Description: "reads", InputSchema: json.RawMessage(`{"type":"object"}`), ReadOnly: true},
		{Name: "write", Description: "writes", InputSchema: json.RawMessage(`{"type":"object"}`)},
	}
	s, err := Start(context.Background(), tools, call)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Shutdown)
	return s
}

func post(t *testing.T, s *Server, header map[string]string, body string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, s.URL, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(headerAuthorization, bearerPrefix+s.Token)
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

// rpc sends a request with the given id and decodes the reply; it reports with Errorf
// because concurrent tests call it from goroutines.
func rpc(t *testing.T, s *Server, id int, method, params string) rpcReply {
	body := `{"jsonrpc":"2.0","id":` + jsonInt(id) + `,"method":"` + method + `"`
	if params != "" {
		body += `,"params":` + params
	}
	req, _ := http.NewRequest(http.MethodPost, s.URL, strings.NewReader(body+"}"))
	req.Header.Set(headerAuthorization, bearerPrefix+s.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Error(err)
		return rpcReply{}
	}
	defer func() { _ = resp.Body.Close() }()
	var r rpcReply
	if resp.Header.Get(headerContentType) != contentTypeJSON || json.NewDecoder(resp.Body).Decode(&r) != nil {
		t.Errorf("%s: bad reply, status %d", method, resp.StatusCode)
	}
	return r
}

func jsonInt(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func echo(_ context.Context, name string, args json.RawMessage) Result {
	return Result{Text: name + " " + string(args), IsError: name == "write"}
}

func TestAccessRules(t *testing.T) {
	s := start(t, echo)
	init := `{"jsonrpc":"2.0","id":1,"method":"initialize"}`
	cases := []struct {
		name   string
		header map[string]string
		want   int
	}{
		{"missing token", map[string]string{headerAuthorization: ""}, http.StatusUnauthorized},
		{"wrong token", map[string]string{headerAuthorization: bearerPrefix + "nope"}, http.StatusUnauthorized},
		{"origin", map[string]string{headerOrigin: "http://evil.example"}, http.StatusForbidden},
		{"ok", nil, http.StatusOK},
	}
	for _, tc := range cases {
		if resp := post(t, s, tc.header, init); resp.StatusCode != tc.want {
			t.Errorf("%s: status %d, want %d", tc.name, resp.StatusCode, tc.want)
		}
	}
	req, _ := http.NewRequest(http.MethodGet, s.URL, nil)
	req.Header.Set(headerAuthorization, bearerPrefix+s.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET status %d", resp.StatusCode)
	}
	if !strings.HasPrefix(s.URL, "http://127.0.0.1:") {
		t.Fatalf("url %s", s.URL)
	}
}

func TestHandshakeAndList(t *testing.T) {
	s := start(t, echo)
	if r := rpc(t, s, 1, "server/discover", ""); r.Error == nil || r.Error.Code != codeMethodNotFound {
		t.Fatalf("discover %+v", r)
	}
	r := rpc(t, s, 2, methodInitialize, `{"protocolVersion":"2025-06-18"}`)
	var init struct {
		ProtocolVersion string `json:"protocolVersion"`
		Capabilities    struct {
			Tools *struct{} `json:"tools"`
		} `json:"capabilities"`
		ServerInfo struct{ Name string } `json:"serverInfo"`
	}
	if err := json.Unmarshal(r.Result, &init); err != nil || init.ProtocolVersion != protocolVersion || init.Capabilities.Tools == nil || init.ServerInfo.Name == "" {
		t.Fatalf("initialize %s", r.Result)
	}
	if resp := post(t, s, nil, `{"jsonrpc":"2.0","method":"notifications/initialized"}`); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("initialized status %d", resp.StatusCode)
	}
	var list struct {
		Tools []struct {
			Name        string          `json:"name"`
			InputSchema json.RawMessage `json:"inputSchema"`
			Annotations struct {
				ReadOnlyHint *bool `json:"readOnlyHint"`
			} `json:"annotations"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(rpc(t, s, 3, methodToolsList, "").Result, &list); err != nil || len(list.Tools) != 2 {
		t.Fatalf("list %v %+v", err, list)
	}
	for _, tl := range list.Tools {
		if tl.Annotations.ReadOnlyHint == nil || *tl.Annotations.ReadOnlyHint != (tl.Name == "read") || len(tl.InputSchema) == 0 {
			t.Fatalf("tool %+v", tl)
		}
	}
}

func TestToolsCall(t *testing.T) {
	s := start(t, echo)
	for _, tc := range []struct {
		name, want string
		isError    bool
	}{{"read", `read {"path":"a"}`, false}, {"write", `write {"path":"a"}`, true}} {
		var res struct {
			Content []struct{ Type, Text string } `json:"content"`
			IsError bool                          `json:"isError"`
		}
		r := rpc(t, s, 1, methodToolsCall, `{"name":"`+tc.name+`","arguments":{"path":"a"}}`)
		if err := json.Unmarshal(r.Result, &res); err != nil || len(res.Content) != 1 || res.Content[0].Type != contentBlockText || res.Content[0].Text != tc.want || res.IsError != tc.isError {
			t.Fatalf("%s: %s", tc.name, r.Result)
		}
	}
}

// blocker records concurrency and blocks each call until released or cancelled.
type blocker struct {
	active, peak atomic.Int32
	started      chan string
	release      chan struct{}
	cancelled    chan string
	returned     atomic.Int32
}

func newBlocker() *blocker {
	return &blocker{started: make(chan string, 8), release: make(chan struct{}), cancelled: make(chan string, 8)}
}

func (b *blocker) call(ctx context.Context, _ string, args json.RawMessage) Result {
	n := b.active.Add(1)
	defer b.active.Add(-1)
	for p := b.peak.Load(); n > p && !b.peak.CompareAndSwap(p, n); p = b.peak.Load() {
	}
	b.started <- string(args)
	defer b.returned.Add(1)
	select {
	case <-b.release:
		return Result{Text: "released"}
	case <-ctx.Done():
		// Slow cleanup proves Shutdown waits for handlers.
		time.Sleep(100 * time.Millisecond)
		b.cancelled <- string(args)
		return Result{Text: "cancelled", IsError: true}
	}
}

func (b *blocker) waitStarted(t *testing.T, n int) {
	t.Helper()
	for range n {
		select {
		case <-b.started:
		case <-time.After(waitLimit):
			t.Fatal("call did not start")
		}
	}
}

func TestConcurrentCallsAndCancel(t *testing.T) {
	b := newBlocker()
	s := start(t, b.call)
	var wg sync.WaitGroup
	for i := range 2 {
		wg.Go(func() { rpc(t, s, 10+i, methodToolsCall, `{"name":"read","arguments":{"n":`+jsonInt(i)+`}}`) })
	}
	b.waitStarted(t, 2)
	if b.peak.Load() != 2 {
		t.Fatalf("peak %d", b.peak.Load())
	}
	post(t, s, nil, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":11,"reason":"x"}}`)
	select {
	case got := <-b.cancelled:
		if got != `{"n":1}` {
			t.Fatalf("cancelled %s", got)
		}
	case <-time.After(waitLimit):
		t.Fatal("cancel did not reach the call")
	}
	close(b.release)
	wg.Wait()
}

func TestShutdownWaitsForHandlers(t *testing.T) {
	b := newBlocker()
	s, err := Start(context.Background(), nil, b.call)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		// The connection is closed under the call, so its error is expected.
		req, _ := http.NewRequest(http.MethodPost, s.URL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"read"}}`))
		req.Header.Set(headerAuthorization, bearerPrefix+s.Token)
		if resp, err := http.DefaultClient.Do(req); err == nil {
			_ = resp.Body.Close()
		}
	}()
	b.waitStarted(t, 1)
	s.Shutdown()
	if b.returned.Load() != 1 {
		t.Fatal("Shutdown returned before the handler")
	}
	resp, err := http.Post(s.URL, contentTypeJSON, bytes.NewReader(nil))
	if err == nil {
		_ = resp.Body.Close()
		t.Fatal("server still accepts requests")
	}
}
