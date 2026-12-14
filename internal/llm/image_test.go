package llm

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

var pixel = Image{MIME: "image/png", Data: []byte("\x89PNG fake"), Label: "Image from read a.png:"}

func TestWireMessagesWithoutImagesUnchanged(t *testing.T) {
	msgs := []Message{
		{Role: RoleSystem, Content: "sys"},
		{Role: RoleUser, Content: "hi"},
		{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "c1", Type: ToolTypeFunction, Function: FunctionCall{Name: "read", Arguments: "{}"}}}},
		{Role: RoleTool, ToolCallID: "c1", Content: "text"},
	}
	plain, _ := json.Marshal(msgs)
	wire, _ := json.Marshal(wireMessages(msgs))
	const want = `[{"role":"system","content":"sys"},{"role":"user","content":"hi"},{"role":"assistant","content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":"read","arguments":"{}"}}]},{"role":"tool","content":"text","tool_call_id":"c1"}]`
	if !bytes.Equal(plain, wire) || string(wire) != want {
		t.Fatalf("got %s", wire)
	}
}

func TestWireMessagesParts(t *testing.T) {
	second := Image{MIME: "image/jpeg", Data: []byte{0xff, 0xd8}}
	msgs := []Message{
		{Role: RoleTool, ToolCallID: "c1", Content: "a.png: image/png, 1x1"},
		{Role: RoleUser, Images: []Image{pixel, second}, Synthetic: true},
		{Role: RoleUser, Content: "look", Images: []Image{second}},
	}
	wire, err := json.Marshal(wireMessages(msgs))
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"role":"tool","content":"a.png: image/png, 1x1","tool_call_id":"c1"},` +
		`{"role":"user","content":[{"type":"text","text":"Image from read a.png:"},{"type":"image_url","image_url":{"url":"data:image/png;base64,iVBORyBmYWtl"}},{"type":"image_url","image_url":{"url":"data:image/jpeg;base64,/9g="}}]},` +
		`{"role":"user","content":[{"type":"text","text":"look"},{"type":"image_url","image_url":{"url":"data:image/jpeg;base64,/9g="}}]}]`
	if string(wire) != want {
		t.Fatalf("got  %s\nwant %s", wire, want)
	}
}

func TestImagesNeverEncoded(t *testing.T) {
	msgs := []Message{{Role: RoleUser, Content: "x", Images: []Image{pixel}}, {Role: RoleUser, Images: []Image{pixel}, Synthetic: true}}
	data, _ := json.Marshal(msgs)
	if strings.Contains(string(data), "PNG") || strings.Contains(string(data), "iVBOR") || strings.Contains(string(data), "ynthetic") {
		t.Fatalf("image data or marker encoded: %s", data)
	}
}

func TestWithoutImages(t *testing.T) {
	plain := []Message{{Role: RoleUser, Content: "a"}, {Role: RoleAssistant, Content: "b"}}
	if got := WithoutImages(plain); &got[0] != &plain[0] {
		t.Fatal("a conversation without images was copied")
	}
	msgs := []Message{
		{Role: RoleUser, Content: "look", Images: []Image{pixel}},
		{Role: RoleTool, ToolCallID: "c1", Content: "read"},
		{Role: RoleUser, Images: []Image{pixel}, Synthetic: true},
		{Role: RoleAssistant, Content: "done"},
	}
	got := WithoutImages(msgs)
	if len(got) != 3 || got[0].Images != nil || got[0].Content != "look" || got[1].Role != RoleTool || got[2].Content != "done" {
		t.Fatalf("got %+v", got)
	}
	if msgs[0].Images == nil || len(msgs) != 4 {
		t.Fatal("the input was modified")
	}
}
