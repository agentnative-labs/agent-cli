package llmtest

import "github.com/agentnative-labs/agent-cli/internal/llm"

// Responses API event and item names, as observed live.
const (
	RespTextDeltaEvent    = "response.output_text.delta"
	RespSummaryDeltaEvent = "response.reasoning_summary_text.delta"
	RespItemDoneEvent     = "response.output_item.done"
	RespCompletedEvent    = "response.completed"
	RespIncompleteEvent   = "response.incomplete"
	RespFailedEvent       = "response.failed"
	RespErrorEvent        = "error"
	RespItemMessage       = "message"
	RespItemFunctionCall  = "function_call"
	RespItemReasoning     = "reasoning"
	respPartOutputText    = "output_text"
	respStatusCompleted   = "completed"
	respFieldType         = "type"
	respFakeResponseID    = "resp_fake"
	respFakeMessageID     = "msg_fake"
)

// RespEvent is one Responses API event: fields plus its type.
func RespEvent(typ string, fields map[string]any) string {
	ev := map[string]any{respFieldType: typ}
	for k, v := range fields {
		ev[k] = v
	}
	return mustJSON(ev)
}

func RespTextDelta(itemID, s string) string {
	return RespEvent(RespTextDeltaEvent, map[string]any{"item_id": itemID, "output_index": 0, "content_index": 0, "delta": s})
}

func RespSummaryDelta(itemID, s string) string {
	return RespEvent(RespSummaryDeltaEvent, map[string]any{"item_id": itemID, "output_index": 0, "summary_index": 0, "delta": s})
}

func RespItemDone(item map[string]any) string {
	return RespEvent(RespItemDoneEvent, map[string]any{"output_index": 0, "item": item})
}

func RespMessageItem(id, text string) map[string]any {
	return map[string]any{
		respFieldType: RespItemMessage, "id": id, "role": llm.RoleAssistant, "status": respStatusCompleted,
		"content": []any{map[string]any{respFieldType: respPartOutputText, "text": text, "annotations": []any{}}},
	}
}

func RespCallItem(id string, c llm.ToolCall) map[string]any {
	return map[string]any{
		respFieldType: RespItemFunctionCall, "id": id, "call_id": c.ID, "name": c.Function.Name,
		"arguments": c.Function.Arguments, "status": respStatusCompleted,
	}
}

func RespReasoningItem(id, encrypted string) map[string]any {
	return map[string]any{respFieldType: RespItemReasoning, "id": id, "summary": []any{}, "content": []any{}, "encrypted_content": encrypted}
}

// RespCompleted ends a response with usage; total is input plus output.
func RespCompleted(input, output int) string {
	return RespEvent(RespCompletedEvent, map[string]any{"response": map[string]any{
		"id": respFakeResponseID, "status": respStatusCompleted,
		"usage": map[string]any{"input_tokens": input, "output_tokens": output, "total_tokens": input + output},
	}})
}

// RespStream writes the events as a Responses API stream, which has no [DONE].
func RespStream(events ...string) Handler {
	return Raw(Events(events...))
}

// RespTextReply is a whole Responses API text answer.
func RespTextReply(s string) Handler {
	return RespStream(RespTextDelta(respFakeMessageID, s), RespItemDone(RespMessageItem(respFakeMessageID, s)), RespCompleted(1, 1))
}
