package llm_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
)

// Cut from a live capture (December 2026) with ids, encrypted content and metadata
// replaced by fake values: a reasoning item, then a tool call.
const capturedToolCall = `event: response.created
data: {"type":"response.created","sequence_number":0,"safety_buffering":false,"response":{"id":"resp_f1","object":"response","status":"in_progress","store":false,"output":[],"usage":null}}

event: response.in_progress
data: {"type":"response.in_progress","sequence_number":1,"safety_buffering":false,"response":{"id":"resp_f1","object":"response","status":"in_progress","output":[],"usage":null}}

event: response.output_item.added
data: {"type":"response.output_item.added","sequence_number":2,"output_index":0,"item":{"type":"reasoning","id":"rs_f1","summary":[],"content":[],"encrypted_content":"enc_f1"}}

event: response.output_item.done
data: {"type":"response.output_item.done","sequence_number":3,"output_index":0,"item":{"type":"reasoning","id":"rs_f1","summary":[],"content":[],"encrypted_content":"enc_f1"}}

event: response.output_item.added
data: {"type":"response.output_item.added","sequence_number":4,"output_index":1,"item":{"type":"function_call","id":"fc_f1","call_id":"call_f1","name":"get_time","arguments":"","status":"in_progress"}}

event: response.function_call_arguments.delta
data: {"type":"response.function_call_arguments.delta","sequence_number":5,"item_id":"fc_f1","output_index":1,"delta":"{\"zone\":","obfuscation":"x"}

event: response.function_call_arguments.delta
data: {"type":"response.function_call_arguments.delta","sequence_number":6,"item_id":"fc_f1","output_index":1,"delta":"\"UTC\"}","obfuscation":"x"}

event: response.function_call_arguments.done
data: {"type":"response.function_call_arguments.done","sequence_number":7,"item_id":"fc_f1","output_index":1,"arguments":"{\"zone\":\"UTC\"}"}

event: response.output_item.done
data: {"type":"response.output_item.done","sequence_number":8,"output_index":1,"item":{"type":"function_call","id":"fc_f1","call_id":"call_f1","name":"get_time","arguments":"{\"zone\":\"UTC\"}","status":"completed"}}

event: response.metadata
data: {"type":"response.metadata","sequence_number":9,"response_id":"resp_f1","metadata":{}}

event: response.completed
data: {"type":"response.completed","sequence_number":10,"response":{"id":"resp_f1","status":"completed","output":[{"type":"reasoning","id":"rs_f1","summary":[],"content":[],"encrypted_content":"enc_f1"},{"type":"function_call","id":"fc_f1","call_id":"call_f1","name":"get_time","arguments":"{\"zone\":\"UTC\"}","status":"completed"}],"usage":{"input_tokens":95,"input_tokens_details":{"cached_tokens":0},"output_tokens":28,"output_tokens_details":{"reasoning_tokens":8},"total_tokens":123}}}

`

// The follow-up answer of the same capture, with fewer text deltas.
const capturedText = `event: response.output_item.added
data: {"type":"response.output_item.added","sequence_number":2,"output_index":0,"item":{"type":"message","id":"msg_f2","role":"assistant","status":"in_progress","content":[],"phase":"final_answer"}}

event: response.content_part.added
data: {"type":"response.content_part.added","sequence_number":3,"item_id":"msg_f2","output_index":0,"content_index":0,"part":{"type":"output_text","text":"","annotations":[],"logprobs":[]}}

event: response.output_text.delta
data: {"type":"response.output_text.delta","sequence_number":4,"item_id":"msg_f2","output_index":0,"content_index":0,"delta":"17 × 23 = 391,","logprobs":[],"safety_buffering":false,"obfuscation":"x"}

event: response.output_text.delta
data: {"type":"response.output_text.delta","sequence_number":5,"item_id":"msg_f2","output_index":0,"content_index":0,"delta":" and the time is 12:00 UTC.","logprobs":[],"safety_buffering":false,"obfuscation":"x"}

event: response.output_text.done
data: {"type":"response.output_text.done","sequence_number":6,"item_id":"msg_f2","output_index":0,"content_index":0,"text":"17 × 23 = 391, and the time is 12:00 UTC.","logprobs":[]}

event: response.content_part.done
data: {"type":"response.content_part.done","sequence_number":7,"item_id":"msg_f2","output_index":0,"content_index":0,"part":{"type":"output_text","text":"17 × 23 = 391, and the time is 12:00 UTC.","annotations":[],"logprobs":[]}}

event: response.output_item.done
data: {"type":"response.output_item.done","sequence_number":8,"output_index":0,"item":{"type":"message","id":"msg_f2","role":"assistant","status":"completed","content":[{"type":"output_text","text":"17 × 23 = 391, and the time is 12:00 UTC.","annotations":[],"logprobs":[]}],"phase":"final_answer"}}

event: response.completed
data: {"type":"response.completed","sequence_number":9,"response":{"id":"resp_f2","status":"completed","usage":{"input_tokens":137,"output_tokens":22,"output_tokens_details":{"reasoning_tokens":0},"total_tokens":159}}}

`

const capturedAnswer = "17 × 23 = 391, and the time is 12:00 UTC."

func respStream(t *testing.T, auth llm.Auth, script ...llmtest.Handler) result {
	t.Helper()
	srv := llmtest.New(t, script...)
	c := llm.NewClient()
	llm.SetBaseBackoff(c, time.Millisecond)
	req := llm.Request{
		Endpoint:    llm.Endpoint{BaseURL: srv.URL, APIKey: testKey, Protocol: llm.ProtocolResponses, Auth: auth},
		Model:       "m",
		Messages:    []llm.Message{{Role: llm.RoleUser, Content: "hi"}},
		IdleTimeout: 5 * time.Second,
	}
	res := result{srv: srv}
	res.resp, res.err = c.Stream(context.Background(), req, func(d llm.Delta) { res.deltas = append(res.deltas, d) })
	return res
}

func (r result) count(kind llm.DeltaKind) int {
	n := 0
	for _, d := range r.deltas {
		if d.Kind == kind {
			n++
		}
	}
	return n
}

func TestResponsesCapturedToolCall(t *testing.T) {
	res := respStream(t, nil, llmtest.Raw(capturedToolCall))
	if res.err != nil {
		t.Fatal(res.err)
	}
	m := res.resp.Message
	if len(m.ToolCalls) != 1 || m.ToolCalls[0] != llmtest.Call("call_f1", "get_time", `{"zone":"UTC"}`) || m.Content != "" || res.count(llm.DeltaText) != 0 {
		t.Fatalf("message %+v", m)
	}
	if res.resp.FinishReason != llm.FinishToolCalls || *res.resp.Usage != (llm.Usage{PromptTokens: 95, CompletionTokens: 28, TotalTokens: 123}) {
		t.Fatalf("finish %q usage %+v", res.resp.FinishReason, res.resp.Usage)
	}
	if len(m.Reasoning) != 1 || string(m.Reasoning[0]) != `{"content":[],"encrypted_content":"enc_f1","summary":[],"type":"reasoning"}` {
		t.Fatalf("reasoning %s", m.Reasoning)
	}
	req := res.srv.Requests()[0]
	if req.Path != "/responses" || req.Header.Get("Authorization") != "Bearer "+testKey {
		t.Fatalf("path %q header %v", req.Path, req.Header)
	}
}

func TestResponsesCapturedText(t *testing.T) {
	res := respStream(t, nil, llmtest.Raw(capturedText))
	if res.err != nil {
		t.Fatal(res.err)
	}
	if res.resp.Message.Content != capturedAnswer || res.text(llm.DeltaText) != capturedAnswer || res.count(llm.DeltaText) != 2 {
		t.Fatalf("content %q deltas %+v", res.resp.Message.Content, res.deltas)
	}
	if res.resp.FinishReason != llm.FinishStop || res.resp.Usage.TotalTokens != 159 || res.resp.Message.ToolCalls != nil {
		t.Fatalf("response %+v", res.resp)
	}
}

// Seen live after a tool result: no text delta, the text only in the done events.
func TestResponsesTextOnlyInItemDone(t *testing.T) {
	res := respStream(t, nil, llmtest.RespStream(
		llmtest.RespEvent("response.output_text.done", map[string]any{"item_id": "msg_f3", "text": "whole"}),
		llmtest.RespItemDone(llmtest.RespMessageItem("msg_f3", "whole")),
		llmtest.RespCompleted(3, 1),
	))
	if res.err != nil {
		t.Fatal(res.err)
	}
	if res.resp.Message.Content != "whole" || res.count(llm.DeltaText) != 1 || res.text(llm.DeltaText) != "whole" {
		t.Fatalf("content %q deltas %+v", res.resp.Message.Content, res.deltas)
	}
}

// Deltas without an item id still count for the message item that completes next.
func TestResponsesUnnamedDeltasNotRepeated(t *testing.T) {
	res := respStream(t, nil, llmtest.RespStream(
		llmtest.RespEvent("response.output_text.delta", map[string]any{"delta": "who"}),
		llmtest.RespEvent("response.output_text.delta", map[string]any{"delta": "le"}),
		llmtest.RespItemDone(llmtest.RespMessageItem("msg_f5", "whole")),
		llmtest.RespCompleted(3, 1),
	))
	if res.err != nil {
		t.Fatal(res.err)
	}
	if res.resp.Message.Content != "whole" || res.count(llm.DeltaText) != 2 || res.text(llm.DeltaText) != "whole" {
		t.Fatalf("content %q deltas %+v", res.resp.Message.Content, res.deltas)
	}
}

func TestResponsesReasoningSummaryAndUnknownEvents(t *testing.T) {
	res := respStream(t, nil, llmtest.RespStream(
		llmtest.RespEvent("response.future_event", map[string]any{"delta": "ignored"}),
		llmtest.RespSummaryDelta("rs_f4", "Multiply "),
		llmtest.RespSummaryDelta("rs_f4", "first."),
		llmtest.RespItemDone(llmtest.RespReasoningItem("rs_f4", "enc_f4")),
		llmtest.RespTextDelta("msg_f4", "391"),
		llmtest.RespItemDone(llmtest.RespMessageItem("msg_f4", "391")),
		llmtest.RespCompleted(4, 2),
	))
	if res.err != nil {
		t.Fatal(res.err)
	}
	if res.text(llm.DeltaReasoning) != "Multiply first." || res.resp.Message.Content != "391" || res.text(llm.DeltaText) != "391" {
		t.Fatalf("deltas %+v", res.deltas)
	}
	if len(res.resp.Message.Reasoning) != 1 || strings.Contains(string(res.resp.Message.Reasoning[0]), `"id"`) {
		t.Fatalf("reasoning %s", res.resp.Message.Reasoning)
	}
}

func TestResponsesIncomplete(t *testing.T) {
	incomplete := llmtest.RespEvent(llmtest.RespIncompleteEvent, map[string]any{"response": map[string]any{
		"status": "incomplete", "incomplete_details": map[string]any{"reason": "max_output_tokens"},
		"usage": map[string]any{"input_tokens": 5, "output_tokens": 7, "total_tokens": 12},
	}})
	res := respStream(t, nil, llmtest.RespStream(llmtest.RespTextDelta("msg_f5", "cut"), incomplete))
	if res.err != nil {
		t.Fatal(res.err)
	}
	if res.resp.FinishReason != llm.FinishLength || res.resp.Message.Content != "cut" || res.resp.Usage.TotalTokens != 12 {
		t.Fatalf("response %+v", res.resp)
	}
}

func TestResponsesStreamErrors(t *testing.T) {
	long := strings.Repeat("y", 1000)
	cases := []struct{ name, event, want string }{
		{"failed", llmtest.RespEvent(llmtest.RespFailedEvent, map[string]any{"response": map[string]any{
			"status": "failed", "error": map[string]any{"code": "server_error", "message": "bad\x1b[31m thing\n" + long},
		}}), "provider error: server_error: bad [31m thing"},
		{"error event", llmtest.RespEvent(llmtest.RespErrorEvent, map[string]any{"code": "rate_limit_exceeded", "message": "slow down", "param": nil}), "provider error: rate_limit_exceeded: slow down"},
		{"nested error event", llmtest.RespEvent(llmtest.RespErrorEvent, map[string]any{"error": map[string]any{"type": "invalid_request_error", "message": "no"}}), "provider error: invalid_request_error: no"},
		{"failed without details", llmtest.RespEvent(llmtest.RespFailedEvent, nil), "provider error: the response failed without details"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := respStream(t, nil, llmtest.RespStream(tc.event))
			if res.err == nil || !strings.HasPrefix(res.err.Error(), tc.want) {
				t.Fatalf("err = %v, want prefix %q", res.err, tc.want)
			}
			if strings.ContainsAny(res.err.Error(), "\x1b\n") || len(res.err.Error()) > 400 {
				t.Fatalf("error not cleaned or bounded: %q", res.err)
			}
			if n := len(res.srv.Requests()); n != 1 {
				t.Fatalf("requests %d", n)
			}
		})
	}
}

func TestResponsesCutStream(t *testing.T) {
	t.Run("nothing received is retried", func(t *testing.T) {
		res := respStream(t, nil, llmtest.Raw(""), llmtest.RespTextReply("ok"))
		if res.err != nil || res.resp.Message.Content != "ok" || len(res.srv.Requests()) != 2 {
			t.Fatalf("err = %v, requests %d", res.err, len(res.srv.Requests()))
		}
	})
	t.Run("cut after a delta is not retried", func(t *testing.T) {
		res := respStream(t, nil, llmtest.RespStream(llmtest.RespTextDelta("msg_f6", "part")), llmtest.RespTextReply("ok"))
		if !errors.Is(res.err, llm.ErrTruncated) || len(res.srv.Requests()) != 1 {
			t.Fatalf("err = %v, requests %d", res.err, len(res.srv.Requests()))
		}
	})
}
