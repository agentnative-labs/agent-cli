package llm_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
)

func responsesConversation() []llm.Message {
	png := func(data, label string) []llm.Image {
		return []llm.Image{{MIME: "image/png", Data: []byte(data), Label: label}}
	}
	return []llm.Message{
		{Role: llm.RoleSystem, Content: "You are a test."},
		{Role: llm.RoleSystem, Content: "Be brief."},
		{Role: llm.RoleUser, Content: "Look", Images: png("png", "Image from read a.png:")},
		{
			Role: llm.RoleAssistant, Content: "Checking.",
			ToolCalls: []llm.ToolCall{llmtest.Call("call_a", "read", `{"path":"a"}`), llmtest.Call("call_b", "bash", `{"command":"ls"}`)},
			Reasoning: []json.RawMessage{json.RawMessage(`{"type":"reasoning","summary":[],"encrypted_content":"enc_old"}`)},
		},
		{Role: llm.RoleTool, ToolCallID: "call_a", Content: "a text"},
		{Role: llm.RoleTool, ToolCallID: "call_b", Content: "ls out"},
		{Role: llm.RoleAssistant, Content: "Done."},
		{Role: llm.RoleUser, Content: "Next"},
		{
			Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{llmtest.Call("call_c", "read", `{"path":"c"}`)},
			Reasoning: []json.RawMessage{json.RawMessage(`{"type":"reasoning","summary":[],"encrypted_content":"enc_new"}`)},
		},
		{Role: llm.RoleTool, ToolCallID: "call_c", Content: "c text"},
		{Role: llm.RoleUser, Images: png("img2", "Image from read c.png:"), Synthetic: true},
	}
}

const wantResponsesBody = `{"model":"m","stream":true,"store":false,"include":["reasoning.encrypted_content"],` +
	`"instructions":"You are a test.\n\nBe brief.","input":[` +
	`{"role":"user","content":[{"type":"input_text","text":"Look"},{"type":"input_text","text":"Image from read a.png:"},{"type":"input_image","image_url":"data:image/png;base64,cG5n"}]},` +
	`{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Checking."}]},` +
	`{"type":"function_call","call_id":"call_a","name":"read","arguments":"{\"path\":\"a\"}"},` +
	`{"type":"function_call","call_id":"call_b","name":"bash","arguments":"{\"command\":\"ls\"}"},` +
	`{"type":"function_call_output","call_id":"call_a","output":"a text"},` +
	`{"type":"function_call_output","call_id":"call_b","output":"ls out"},` +
	`{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Done."}]},` +
	`{"role":"user","content":[{"type":"input_text","text":"Next"}]},` +
	`{"type":"reasoning","summary":[],"encrypted_content":"enc_new"},` +
	`{"type":"function_call","call_id":"call_c","name":"read","arguments":"{\"path\":\"c\"}"},` +
	`{"type":"function_call_output","call_id":"call_c","output":"c text"},` +
	`{"role":"user","content":[{"type":"input_text","text":"Image from read c.png:"},{"type":"input_image","image_url":"data:image/png;base64,aW1nMg=="}]}` +
	`],"tools":[{"type":"function","name":"read","description":"Reads.","parameters":{"type":"object"},"strict":false}],` +
	`"reasoning":{"effort":"medium","summary":"auto"}}`

func TestResponsesEncodeConversation(t *testing.T) {
	tools := []llm.ToolDef{{Type: llm.ToolTypeFunction, Function: llm.FunctionDef{Name: "read", Description: "Reads.", Parameters: json.RawMessage(`{"type":"object"}`)}}}
	body, err := llm.EncodeResponses(llm.Request{Model: "m", Messages: responsesConversation(), Tools: tools, Effort: "medium"})
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != wantResponsesBody {
		t.Fatalf("body\n%s\nwant\n%s", body, wantResponsesBody)
	}
	if strings.Contains(string(body), `"id"`) || strings.Contains(string(body), "enc_old") {
		t.Fatalf("item id or reasoning of an earlier turn sent: %s", body)
	}
}

func TestResponsesEncodeWithoutEffort(t *testing.T) {
	body, err := llm.EncodeResponses(llm.Request{Model: "m", Messages: []llm.Message{{Role: llm.RoleUser, Content: "hi"}}})
	if err != nil {
		t.Fatal(err)
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(body, &keys); err != nil {
		t.Fatal(err)
	}
	if _, ok := keys["reasoning"]; ok {
		t.Fatalf("reasoning sent without effort: %s", body)
	}
	if string(keys["store"]) != "false" || string(keys["input"]) != `[{"role":"user","content":[{"type":"input_text","text":"hi"}]}]` {
		t.Fatalf("body %s", body)
	}
}

// Once the user writes again, the reasoning of the turn before is dropped.
func TestResponsesReasoningOnlyCurrentTurn(t *testing.T) {
	msgs := responsesConversation()
	msgs = append(msgs, llm.Message{Role: llm.RoleAssistant, Content: "391."}, llm.Message{Role: llm.RoleUser, Content: "again"})
	body, err := llm.EncodeResponses(llm.Request{Model: "m", Messages: msgs})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "enc_") {
		t.Fatalf("reasoning of an earlier turn replayed: %s", body)
	}
}

func TestReasoningNeverEncoded(t *testing.T) {
	m := llm.Message{Role: llm.RoleAssistant, Content: "x", Reasoning: []json.RawMessage{json.RawMessage(`{"encrypted_content":"enc_secret"}`)}}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "enc_secret") || strings.Contains(string(b), "easoning") {
		t.Fatalf("reasoning encoded: %s", b)
	}
}
