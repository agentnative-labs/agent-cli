package llm_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
)

const testKey = "test-key"

type result struct {
	resp   llm.Response
	deltas []llm.Delta
	err    error
	srv    *llmtest.Server
}

func streamWith(t *testing.T, req llm.Request, script ...llmtest.Handler) result {
	t.Helper()
	srv := llmtest.New(t, script...)
	c := llm.NewClient()
	llm.SetBaseBackoff(c, time.Millisecond)
	req.Endpoint = llm.Endpoint{BaseURL: srv.URL, APIKey: testKey, Headers: map[string]string{"X-Test": "1"}}
	req.Model = "m/x"
	req.Messages = []llm.Message{{Role: llm.RoleUser, Content: "hi"}}
	if req.IdleTimeout == 0 {
		req.IdleTimeout = 5 * time.Second
	}
	var res result
	res.srv = srv
	res.resp, res.err = c.Stream(context.Background(), req, func(d llm.Delta) { res.deltas = append(res.deltas, d) })
	return res
}

func stream(t *testing.T, script ...llmtest.Handler) result {
	t.Helper()
	return streamWith(t, llm.Request{}, script...)
}

func (r result) text(kind llm.DeltaKind) string {
	var b strings.Builder
	for _, d := range r.deltas {
		if d.Kind == kind {
			b.WriteString(d.Text)
		}
	}
	return b.String()
}

func TestPlainText(t *testing.T) {
	for _, withUsage := range []bool{true, false} {
		chunks := []string{llmtest.Text("Hel"), llmtest.Text("lo"), llmtest.Finish(llm.FinishStop)}
		if withUsage {
			chunks = append(chunks, llmtest.Usage(10, 2))
		}
		res := stream(t, llmtest.SSE(chunks...))
		if res.err != nil {
			t.Fatal(res.err)
		}
		if res.resp.Message.Content != "Hello" || res.resp.Message.Role != llm.RoleAssistant || res.resp.FinishReason != llm.FinishStop {
			t.Fatalf("unexpected response %+v", res.resp)
		}
		if got := res.text(llm.DeltaText); got != "Hello" {
			t.Fatalf("deltas %q", got)
		}
		if res.deltas[0].Kind != llm.DeltaFirstByte {
			t.Fatalf("first delta %v, want first byte", res.deltas[0].Kind)
		}
		if withUsage != (res.resp.Usage != nil) || (withUsage && res.resp.Usage.TotalTokens != 12) {
			t.Fatalf("usage %+v, want present=%v", res.resp.Usage, withUsage)
		}
		req := res.srv.Requests()[0]
		if !req.Stream || !req.StreamOptions["include_usage"] || req.ReasoningEffort != nil || req.Tools != nil {
			t.Fatalf("unexpected request %+v", req)
		}
		if req.Header.Get("Authorization") != "Bearer "+testKey || req.Header.Get("X-Test") != "1" {
			t.Fatalf("headers %v", req.Header)
		}
	}
}

func TestRequestEffortAndTools(t *testing.T) {
	tools := []llm.ToolDef{{Type: llm.ToolTypeFunction, Function: llm.FunctionDef{Name: "read", Parameters: []byte(`{"type":"object"}`)}}}
	res := streamWith(t, llm.Request{Effort: "high", Tools: tools}, llmtest.TextReply("ok"))
	if res.err != nil {
		t.Fatal(res.err)
	}
	req := res.srv.Requests()[0]
	if req.ReasoningEffort == nil || *req.ReasoningEffort != "high" || len(req.Tools) != 1 || req.Tools[0].Function.Name != "read" {
		t.Fatalf("unexpected request %+v", req)
	}
}

func TestToolCallFragments(t *testing.T) {
	args := `{"command":"echo hello world","timeout":5}`
	chunks := []string{llmtest.ToolCall(0, "call_1", "bash", "")}
	for _, r := range args {
		chunks = append(chunks, llmtest.ToolCall(0, "", "", string(r)))
	}
	res := stream(t, llmtest.SSE(append(chunks, llmtest.Finish(llm.FinishToolCalls))...))
	if res.err != nil {
		t.Fatal(res.err)
	}
	calls := res.resp.Message.ToolCalls
	if len(calls) != 1 || calls[0].ID != "call_1" || calls[0].Function.Name != "bash" || calls[0].Function.Arguments != args {
		t.Fatalf("calls %+v", calls)
	}
}

func TestParallelToolCalls(t *testing.T) {
	const none = -1
	cases := []struct {
		name   string
		chunks []string
		ids    []string
	}{
		{"indexes", []string{
			llmtest.ToolCall(0, "a", "read", `{"path":`),
			llmtest.ToolCall(1, "b", "bash", `{"command":`),
			llmtest.ToolCall(0, "", "", `"x"}`),
			llmtest.ToolCall(1, "", "", `"ls"}`),
		}, []string{"a", "b"}},
		{"same index distinct ids", []string{
			llmtest.ToolCall(0, "a", "read", `{"path":`),
			llmtest.ToolCall(0, "", "", `"x"}`),
			llmtest.ToolCall(0, "b", "bash", `{"command":`),
			llmtest.ToolCall(0, "", "", `"ls"}`),
		}, []string{"a", "b"}},
		{"no index no id", []string{
			llmtest.ToolCall(none, "", "read", `{"path":`),
			llmtest.ToolCall(none, "", "", `"x"}`),
			llmtest.ToolCall(none, "", "bash", `{"command":"ls"}`),
		}, nil},
		{"id only", []string{
			llmtest.ToolCall(none, "a", "read", `{"path":`),
			llmtest.ToolCall(none, "b", "bash", `{"command":"ls"}`),
			llmtest.ToolCall(none, "a", "", `"x"}`),
		}, []string{"a", "b"}},
		{"missing id on later chunks", []string{
			llmtest.ToolCall(0, "a", "read", ""),
			llmtest.ToolCall(0, "", "", `{"path":"x"}`),
			llmtest.ToolCall(1, "b", "bash", `{"command"`),
			llmtest.ToolCall(1, "", "", `:"ls"}`),
		}, []string{"a", "b"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// finish_reason "stop" proves tool calls are not gated on "tool_calls".
			res := stream(t, llmtest.SSE(append(tc.chunks, llmtest.Finish(llm.FinishStop))...))
			if res.err != nil {
				t.Fatal(res.err)
			}
			calls := res.resp.Message.ToolCalls
			if len(calls) != 2 {
				t.Fatalf("got %d calls: %+v", len(calls), calls)
			}
			want := [][2]string{{"read", `{"path":"x"}`}, {"bash", `{"command":"ls"}`}}
			for i, c := range calls {
				if c.Function.Name != want[i][0] || c.Function.Arguments != want[i][1] || c.Type != llm.ToolTypeFunction {
					t.Fatalf("call %d = %+v", i, c)
				}
				if tc.ids != nil && c.ID != tc.ids[i] {
					t.Fatalf("call %d id %q, want %q", i, c.ID, tc.ids[i])
				}
			}
			if calls[0].ID == "" || calls[0].ID == calls[1].ID {
				t.Fatalf("ids not unique: %q %q", calls[0].ID, calls[1].ID)
			}
		})
	}
}

func TestReasoningVariants(t *testing.T) {
	for _, field := range []string{"reasoning_content", "reasoning"} {
		res := stream(t, llmtest.SSE(llmtest.Reasoning(field, "think"), llmtest.Reasoning(field, "ing"), llmtest.Text("answer"), llmtest.Finish(llm.FinishStop)))
		if res.err != nil {
			t.Fatal(res.err)
		}
		if res.text(llm.DeltaReasoning) != "thinking" || res.resp.Message.Content != "answer" {
			t.Fatalf("%s: %+v", field, res.resp.Message)
		}
	}
}

func TestSSEDetails(t *testing.T) {
	long := strings.Repeat("x", 1<<20)
	cases := []struct {
		name string
		body string
		want string
	}{
		{"comments and CRLF", ": keep-alive\r\n\r\ndata: " + llmtest.Text("a") + "\r\n\r\n: ping\r\n\r\ndata: " + llmtest.Finish(llm.FinishStop) + "\r\n\r\ndata: [DONE]\r\n\r\n", "a"},
		{"multi-line data", "data: {\"choices\":[{\"index\":0,\ndata: \"delta\":{\"content\":\"multi\"},\"finish_reason\":\"stop\"}]}\n\n", "multi"},
		{"very long line", llmtest.Events(llmtest.Text(long), llmtest.Finish(llm.FinishStop)) + "data: [DONE]\n\n", long},
		{"no DONE but finish reason", llmtest.Events(llmtest.Text("done"), llmtest.Finish(llm.FinishStop)), "done"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := stream(t, llmtest.Raw(tc.body))
			if res.err != nil {
				t.Fatal(res.err)
			}
			if res.resp.Message.Content != tc.want {
				t.Fatalf("content length %d, want %d", len(res.resp.Message.Content), len(tc.want))
			}
		})
	}
}

// Fixtures mirror chunks captured from real gateways.
func TestGatewayFixtures(t *testing.T) {
	const usage = `"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}`
	cases := []struct {
		name      string
		chunks    []string
		done      bool
		text      string
		reasoning string
		calls     [][3]string
	}{
		{"router openai: no role, id only first, usage with finish, no DONE", []string{
			`{"id":"x","object":"chat.completion.chunk","created":1,"model":"gpt","choices":[{"index":0,"delta":{"content":"Let me "},"finish_reason":null}]}`,
			`{"id":"x","object":"chat.completion.chunk","created":1,"model":"gpt","choices":[{"index":0,"delta":{"content":"read."},"finish_reason":null}]}`,
			`{"id":"x","object":"chat.completion.chunk","created":1,"model":"gpt","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"read","arguments":""}}]},"finish_reason":null}]}`,
			`{"id":"x","object":"chat.completion.chunk","created":1,"model":"gpt","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"path\":"}}]},"finish_reason":null}]}`,
			`{"id":"x","object":"chat.completion.chunk","created":1,"model":"gpt","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"x\"}"}}]},"finish_reason":null}]}`,
			`{"id":"x","object":"chat.completion.chunk","created":1,"model":"gpt","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],` + usage + `}`,
		}, false, "Let me read.", "", [][3]string{{"call_a", "read", `{"path":"x"}`}}},
		{"router other backend: role first, reasoning, id on every chunk", []string{
			`{"choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":null}]}`,
			`{"choices":[{"index":0,"delta":{"reasoning_content":"Need the "},"finish_reason":null}]}`,
			`{"choices":[{"index":0,"delta":{"reasoning_content":"file."},"finish_reason":null}]}`,
			`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"name":"read","arguments":""},"id":"call_b"}]},"finish_reason":null}]}`,
			`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"path\":\"x\"}"},"id":"call_b"}]},"finish_reason":null}]}`,
			`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"function":{"name":"bash","arguments":"{\"command\":"},"id":"call_c"}]},"finish_reason":null}]}`,
			`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"function":{"arguments":"\"ls\"}"},"id":"call_c"}]},"finish_reason":null}]}`,
			`{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
			`{"choices":[],` + usage + `}`,
		}, true, "", "Need the file.", [][3]string{{"call_b", "read", `{"path":"x"}`}, {"call_c", "bash", `{"command":"ls"}`}}},
		{"openrouter: null content, duplicated finish with usage, extra fields", []string{
			`{"id":"gen-1","provider":"OpenAI","model":"openai/gpt","object":"chat.completion.chunk","created":1,"choices":[{"index":0,"delta":{"role":"assistant","content":"Reading"},"finish_reason":null,"native_finish_reason":null,"logprobs":null}]}`,
			`{"id":"gen-1","provider":"OpenAI","model":"openai/gpt","choices":[{"index":0,"delta":{"role":"assistant","content":null,"tool_calls":[{"index":0,"id":"call_d","type":"function","function":{"name":"read","arguments":""}}]},"finish_reason":null,"native_finish_reason":null}]}`,
			`{"id":"gen-1","provider":"OpenAI","model":"openai/gpt","choices":[{"index":0,"delta":{"role":"assistant","content":null,"tool_calls":[{"index":0,"type":"function","function":{"arguments":"{\"path\":\"x\"}"}}]},"finish_reason":null,"native_finish_reason":null}]}`,
			`{"id":"gen-1","provider":"OpenAI","model":"openai/gpt","choices":[{"index":0,"delta":{"role":"assistant","content":null},"finish_reason":"tool_calls","native_finish_reason":"tool_calls"}]}`,
			`{"id":"gen-1","provider":"OpenAI","model":"openai/gpt","service_tier":"default","choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":"tool_calls","native_finish_reason":"tool_calls"}],` + usage + `}`,
		}, true, "Reading", "", [][3]string{{"call_d", "read", `{"path":"x"}`}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := llmtest.Events(tc.chunks...)
			if tc.done {
				body += "data: [DONE]\n\n"
			}
			res := stream(t, llmtest.Raw(body))
			if res.err != nil {
				t.Fatal(res.err)
			}
			m := res.resp.Message
			if m.Content != tc.text || res.text(llm.DeltaText) != tc.text || res.text(llm.DeltaReasoning) != tc.reasoning || res.resp.FinishReason != llm.FinishToolCalls {
				t.Fatalf("message %+v finish %q", m, res.resp.FinishReason)
			}
			if res.resp.Usage == nil || res.resp.Usage.TotalTokens != 15 {
				t.Fatalf("usage %+v", res.resp.Usage)
			}
			if len(m.ToolCalls) != len(tc.calls) {
				t.Fatalf("calls %+v", m.ToolCalls)
			}
			for i, want := range tc.calls {
				c := m.ToolCalls[i]
				if c.ID != want[0] || c.Function.Name != want[1] || c.Function.Arguments != want[2] || c.Type != llm.ToolTypeFunction {
					t.Fatalf("call %d %+v", i, c)
				}
			}
			if n := len(res.srv.Requests()); n != 1 {
				t.Fatalf("requests %d", n)
			}
		})
	}
}

func TestTruncatedStream(t *testing.T) {
	res := stream(t, llmtest.Raw(llmtest.Events(llmtest.Text("partial"))))
	if !errors.Is(res.err, llm.ErrTruncated) {
		t.Fatalf("err = %v, want truncated", res.err)
	}
	if n := len(res.srv.Requests()); n != 1 {
		t.Fatalf("retried after bytes were delivered: %d requests", n)
	}
}

func TestInStreamError(t *testing.T) {
	res := stream(t, llmtest.Raw(llmtest.Events(llmtest.Text("a"), `{"error":{"message":"upstream overloaded","code":502}}`)))
	if res.err == nil || !strings.Contains(res.err.Error(), "upstream overloaded") {
		t.Fatalf("err = %v", res.err)
	}
}

func TestIdleTimeout(t *testing.T) {
	stall := func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(llmtest.Events(llmtest.Text("a"))))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}
	res := streamWith(t, llm.Request{IdleTimeout: 100 * time.Millisecond}, stall)
	if !errors.Is(res.err, llm.ErrIdleTimeout) {
		t.Fatalf("err = %v, want idle timeout", res.err)
	}
}

func TestRetries(t *testing.T) {
	t.Run("429 honours Retry-After", func(t *testing.T) {
		start := time.Now()
		res := stream(t, llmtest.Status(http.StatusTooManyRequests, map[string]string{"Retry-After": "1"}, "slow down"), llmtest.TextReply("ok"))
		if res.err != nil || res.resp.Message.Content != "ok" {
			t.Fatalf("err = %v", res.err)
		}
		if len(res.srv.Requests()) != 2 || time.Since(start) < time.Second {
			t.Fatalf("requests %d after %s", len(res.srv.Requests()), time.Since(start))
		}
	})
	t.Run("500 before first byte", func(t *testing.T) {
		res := stream(t, llmtest.Status(http.StatusInternalServerError, nil, "boom"), llmtest.TextReply("ok"))
		if res.err != nil || len(res.srv.Requests()) != 2 {
			t.Fatalf("err = %v, requests %d", res.err, len(res.srv.Requests()))
		}
	})
	t.Run("gives up after max attempts", func(t *testing.T) {
		fail := llmtest.Status(http.StatusBadGateway, nil, "bad gateway")
		res := stream(t, fail, fail, fail)
		if res.err == nil || !strings.Contains(res.err.Error(), "502") || len(res.srv.Requests()) != 3 {
			t.Fatalf("err = %v, requests %d", res.err, len(res.srv.Requests()))
		}
	})
	t.Run("no retry on 400", func(t *testing.T) {
		res := stream(t, llmtest.Status(http.StatusBadRequest, nil, `{"error":"bad tool schema"}`))
		if res.err == nil || !strings.Contains(res.err.Error(), "400") || !strings.Contains(res.err.Error(), "bad tool schema") {
			t.Fatalf("err = %v", res.err)
		}
		if len(res.srv.Requests()) != 1 {
			t.Fatalf("requests %d", len(res.srv.Requests()))
		}
	})
}

// Up to 60 seconds of Retry-After are waited for, so the deadline ends the wait; a
// longer request fails at once with the provider error.
func TestRetryAfterBound(t *testing.T) {
	attempt := func(retryAfter string) error {
		srv := llmtest.New(t, llmtest.Status(http.StatusTooManyRequests, map[string]string{"Retry-After": retryAfter}, "slow down"))
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		_, err := llm.NewClient().Stream(ctx, llm.Request{Endpoint: llm.Endpoint{BaseURL: srv.URL}}, func(llm.Delta) {})
		if n := len(srv.Requests()); n != 1 {
			t.Fatalf("Retry-After %s: %d requests", retryAfter, n)
		}
		return err
	}
	if err := attempt("60"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Retry-After 60: err = %v", err)
	}
	if err := attempt("61"); errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "HTTP 429") || !strings.Contains(err.Error(), "retry after 1m1s") {
		t.Fatalf("Retry-After 61: err = %v", err)
	}
}
