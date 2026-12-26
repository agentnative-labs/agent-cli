package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/claudecodetest"
	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

// writePNG writes a small solid PNG into dir and returns its bytes.
func writePNG(t *testing.T, dir, name string, c color.Color) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	draw.Draw(img, img.Bounds(), &image.Uniform{C: c}, image.Point{}, draw.Src)
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func readCall(id, path string) llm.ToolCall {
	return llmtest.Call(id, tool.ReadName, fmt.Sprintf(`{"path":%q}`, path))
}

// imageMessages returns the indexes of the request's messages sent as parts arrays.
func imageMessages(req llmtest.Request) []int {
	var out []int
	for i, parts := range req.Parts {
		if parts != nil {
			out = append(out, i)
		}
	}
	return out
}

// assertNoImages checks that the conversation holds no image data and no synthetic message.
func assertNoImages(t *testing.T, msgs []llm.Message) {
	t.Helper()
	for _, m := range msgs {
		if m.Images != nil || m.Synthetic {
			t.Fatalf("image left in the conversation: %+v", m)
		}
	}
	assertHistory(t, msgs)
}

func TestImageReadShownForOneTurn(t *testing.T) {
	h := newHarness(t, 10, llmtest.ToolReply(readCall("c1", "a.png")), llmtest.TextReply("red"))
	data := writePNG(t, h.dir, "a.png", color.RGBA{R: 255, A: 255})
	if text, err := h.run(context.Background()); err != nil || text != "red" {
		t.Fatalf("%q %v", text, err)
	}
	req := h.srv.Requests()[1]
	n := len(req.Messages)
	tm, im := req.Messages[n-2], req.Messages[n-1]
	if tm.Role != llm.RoleTool || req.Parts[n-2] != nil || !strings.HasPrefix(tm.Content, "a.png: image/png, 4x4. The image is shown to you during this turn only") {
		t.Fatalf("tool message %+v", tm)
	}
	parts := req.Parts[n-1]
	if im.Role != llm.RoleUser || len(parts) != 2 || parts[0].Text != "Image from read a.png:" || parts[1].Type != llm.PartImageURL ||
		len(im.Images) != 1 || im.Images[0].MIME != tool.MIMEPNG || !bytes.Equal(im.Images[0].Data, data) {
		t.Fatalf("image message %+v %+v", im, parts)
	}
	assertHistory(t, req.Messages)
	assertNoImages(t, h.params.Conversation.Messages)
	followUp(t, h, 1)
	if reqs := h.srv.Requests(); len(imageMessages(reqs[len(reqs)-1])) != 0 {
		t.Fatal("the image was sent again in the next turn")
	}
}

func TestImagesOfOneTurnInOneMessage(t *testing.T) {
	h := newHarness(t, 10, llmtest.ToolReply(readCall("c1", "a.png"), readCall("c2", "notes.txt"), readCall("c3", "b.png"), readCall("c4", "c.png")), llmtest.TextReply("seen"))
	want := [][]byte{
		writePNG(t, h.dir, "a.png", color.RGBA{R: 255, A: 255}),
		writePNG(t, h.dir, "b.png", color.RGBA{G: 255, A: 255}),
		writePNG(t, h.dir, "c.png", color.RGBA{B: 255, A: 255}),
	}
	if err := os.WriteFile(filepath.Join(h.dir, "notes.txt"), []byte("text\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := h.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	req := h.srv.Requests()[1]
	idx := imageMessages(req)
	if len(idx) != 1 || idx[0] != len(req.Messages)-1 || len(toolMessages(t, req)) != 4 {
		t.Fatalf("image messages at %v of %d", idx, len(req.Messages))
	}
	m, parts := req.Messages[idx[0]], req.Parts[idx[0]]
	if len(m.Images) != 3 || len(parts) != 6 {
		t.Fatalf("images %d parts %d", len(m.Images), len(parts))
	}
	for i, name := range []string{"a.png", "b.png", "c.png"} {
		if parts[2*i].Text != "Image from read "+name+":" || !bytes.Equal(m.Images[i].Data, want[i]) {
			t.Fatalf("image %d: %q", i, parts[2*i].Text)
		}
	}
	assertHistory(t, req.Messages)
	assertNoImages(t, h.params.Conversation.Messages)
}

func TestImageCancelledAfterTools(t *testing.T) {
	h := newHarness(t, 10, llmtest.ToolReply(readCall("c1", "a.png"), probeCall("c2", "p", 0)))
	writePNG(t, h.dir, "a.png", color.RGBA{R: 255, A: 255})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.probe.onStart = func(string) { cancel() }
	if _, err := h.run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v", err)
	}
	msgs := h.params.Conversation.Messages
	assertNoImages(t, msgs)
	if last := msgs[len(msgs)-1]; last.Role != llm.RoleTool || last.ToolCallID != "c2" {
		t.Fatalf("last message %+v", last)
	}
	followUp(t, h, 2)
}

func TestImageDroppedWhenStepLimitIsHit(t *testing.T) {
	h := newHarness(t, 1, llmtest.ToolReply(readCall("c1", "a.png")))
	writePNG(t, h.dir, "a.png", color.RGBA{R: 255, A: 255})
	if _, err := h.run(context.Background()); err == nil || err.Error() != errMaxSteps(1).Error() {
		t.Fatalf("err %v", err)
	}
	assertNoImages(t, h.params.Conversation.Messages)
	followUp(t, h, 1)
}

func TestImageDroppedWhenOutputIsCutOff(t *testing.T) {
	h := newHarness(t, 10, llmtest.ToolReply(readCall("c1", "a.png")), llmtest.SSE(llmtest.Text("partial"), llmtest.Finish(llm.FinishLength)))
	writePNG(t, h.dir, "a.png", color.RGBA{R: 255, A: 255})
	if _, err := h.run(context.Background()); !errors.Is(err, ErrOutputCutOff) {
		t.Fatalf("err %v", err)
	}
	if reqs := h.srv.Requests(); len(imageMessages(reqs[1])) != 1 {
		t.Fatal("the cut-off request did not carry the image")
	}
	assertNoImages(t, h.params.Conversation.Messages)
	followUp(t, h, 1)
	if reqs := h.srv.Requests(); len(imageMessages(reqs[2])) != 0 {
		t.Fatal("the image was sent after the cut-off")
	}
}

func TestImageDroppedWhenRequestFails(t *testing.T) {
	h := newHarness(t, 10, llmtest.ToolReply(readCall("c1", "a.png")), llmtest.Status(http.StatusBadRequest, nil, "image input is not supported"))
	writePNG(t, h.dir, "a.png", color.RGBA{R: 255, A: 255})
	if _, err := h.run(context.Background()); err == nil || !strings.Contains(err.Error(), "HTTP 400") {
		t.Fatalf("err %v", err)
	}
	if reqs := h.srv.Requests(); len(imageMessages(reqs[1])) != 1 {
		t.Fatal("the failed request did not carry the image")
	}
	assertNoImages(t, h.params.Conversation.Messages)
	followUp(t, h, 1)
	if reqs := h.srv.Requests(); len(imageMessages(reqs[2])) != 0 {
		t.Fatal("the image was sent after the failure")
	}
}

func TestBridgedReadReturnsImageBlock(t *testing.T) {
	h := newBridgeHarness(t, "")
	data := writePNG(t, h.dir, "a.png", color.RGBA{R: 255, A: 255})
	h.params.Prompt = script(claudecodetest.Turn{Calls: []claudecodetest.Call{ccCall(tool.ReadName, map[string]string{tool.ArgPath: "a.png"})}}, claudecodetest.Turn{Text: "red"})
	if text, err := h.run(context.Background()); err != nil || text != "red" {
		t.Fatalf("%q %v", text, err)
	}
	raw := recordsFor(t, h, bridgedModel)[0].RawResults
	var res struct {
		Content []struct{ Type, Text, Data, MimeType string }
	}
	if len(raw) != 1 || json.Unmarshal(raw[0], &res) != nil || len(res.Content) != 2 {
		t.Fatalf("results %s", raw)
	}
	text, img := res.Content[0], res.Content[1]
	if text.Type != "text" || !strings.HasPrefix(text.Text, "a.png: image/png, 4x4.") ||
		img.Type != "image" || img.MimeType != tool.MIMEPNG || img.Data != base64.StdEncoding.EncodeToString(data) {
		t.Fatalf("content %+v", res.Content)
	}
	assertNoImages(t, h.params.Conversation.Messages)
}

func TestTranscriptSkipsSyntheticMessage(t *testing.T) {
	unseen := []llm.Message{{Role: llm.RoleUser, Content: "Image from read a.png:", Synthetic: true}}
	if got := withTranscript(unseen, "next"); got != "next" {
		t.Fatalf("transcript %q", got)
	}
}

func TestSubagentReadsImage(t *testing.T) {
	alpha := Definition{Name: "alpha", Prompt: "alpha prompt", Model: "fake/model-a", Tools: []string{tool.ReadName}}
	h := newSubHarness(t, []string{"alpha"}, alpha)
	data := writePNG(t, h.dir, "a.png", color.RGBA{R: 255, A: 255})
	h.srv.Route(llmtest.ByModel("model-a"), llmtest.ToolReply(readCall("s1", "a.png")), llmtest.TextReply("a red square"))
	h.srv.Enqueue(llmtest.ToolReply(agentCall("c1", "alpha", "describe a.png", "")), llmtest.TextReply("done"))
	if text, err := h.run(context.Background()); err != nil || text != "done" {
		t.Fatalf("%q %v", text, err)
	}
	subReqs := requestsFor(h, "model-a")
	if len(subReqs) != 2 || len(imageMessages(subReqs[1])) != 1 || !bytes.Equal(subReqs[1].Messages[len(subReqs[1].Messages)-1].Images[0].Data, data) {
		t.Fatalf("subagent requests %d", len(subReqs))
	}
	parent := requestsFor(h, "model-x")[1]
	if msgs := toolMessages(t, parent); len(imageMessages(parent)) != 0 || len(msgs) != 1 || msgs[0].Content != "a red square" {
		t.Fatalf("parent request %+v", parent.Messages)
	}
	assertNoImages(t, h.params.Conversation.Messages)
}
