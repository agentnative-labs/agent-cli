package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"io"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/claudecodetest"
	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

const (
	blockText  = "text"
	blockImage = "image"
	blockB64   = "base64"
)

// promptImages are a PNG and a JPEG that went through the processing entry point, as an attachment does.
func promptImages(t *testing.T) []llm.Image {
	t.Helper()
	encoders := []func(io.Writer, image.Image) error{
		png.Encode,
		func(w io.Writer, m image.Image) error { return jpeg.Encode(w, m, nil) },
	}
	colors := []color.Color{color.RGBA{R: 255, A: 255}, color.RGBA{B: 255, A: 255}}
	var out []llm.Image
	for i, encode := range encoders {
		src := image.NewRGBA(image.Rect(0, 0, 6, 4))
		draw.Draw(src, src.Bounds(), &image.Uniform{C: colors[i]}, image.Point{}, draw.Src)
		var b bytes.Buffer
		if err := encode(&b, src); err != nil {
			t.Fatal(err)
		}
		img, err := tool.ProcessImage(context.Background(), "", b.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, llm.Image{MIME: img.MIME, Data: img.Data})
	}
	return out
}

func TestPromptImagesOpenAI(t *testing.T) {
	h := newHarness(t, 10, llmtest.TextReply("seen"))
	h.params.Prompt = "look\n[Image #1]: /tmp/a.png (shown during this turn only; read the file to see it again)"
	h.params.Images = promptImages(t)
	if _, err := h.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	req := h.srv.Requests()[0]
	user := len(req.Messages) - 1
	parts, m := req.Parts[user], req.Messages[user]
	if len(parts) != 3 || parts[0].Type != llm.PartText || parts[0].Text != h.params.Prompt || parts[1].Type != llm.PartImageURL || parts[2].Type != llm.PartImageURL ||
		len(m.Images) != 2 || m.Images[0].MIME != tool.MIMEPNG || !bytes.Equal(m.Images[0].Data, h.params.Images[0].Data) ||
		m.Images[1].MIME != tool.MIMEJPEG || !bytes.Equal(m.Images[1].Data, h.params.Images[1].Data) {
		t.Fatalf("user message %+v %+v", m, parts)
	}
	msgs := h.params.Conversation.Messages
	assertNoImages(t, msgs)
	if got := msgs[1]; got.Role != llm.RoleUser || got.Content != h.params.Prompt {
		t.Fatalf("stored message %+v", got)
	}
}

func assertImageBlocks(t *testing.T, blocks []claudecodetest.Block, images []llm.Image) {
	t.Helper()
	if len(blocks) != 1+len(images) || blocks[0].Type != blockText {
		t.Fatalf("blocks %+v", blocks)
	}
	for i, img := range images {
		b := blocks[i+1]
		data, err := base64.StdEncoding.DecodeString(b.Source.Data)
		if b.Type != blockImage || b.Source.Type != blockB64 || b.Source.MediaType != img.MIME || err != nil || !bytes.Equal(data, img.Data) {
			t.Fatalf("image block %d: %+v", i, b)
		}
	}
}

func TestPromptImagesBridged(t *testing.T) {
	h := newBridgeHarness(t, "")
	h.params.Images = promptImages(t)
	first := script(claudecodetest.Turn{Text: "one"})
	if _, err := chat(t, h, first); err != nil {
		t.Fatal(err)
	}
	rec := takeRecords(t, h)
	if len(rec) != 1 || rec[0].Flag("--session-id") == "" || rec[0].Blocks[0].Text != first {
		t.Fatalf("first turn %+v", rec)
	}
	assertImageBlocks(t, rec[0].Blocks, h.params.Images)

	// The next turn resumes the session and carries only its own attachment.
	h.params.Images = promptImages(t)[1:]
	if _, err := chat(t, h, script(claudecodetest.Turn{Text: "two"})); err != nil {
		t.Fatal(err)
	}
	rec = takeRecords(t, h)
	if len(rec) != 1 || rec[0].Flag("--resume") == "" {
		t.Fatalf("second turn %+v", rec)
	}
	assertImageBlocks(t, rec[0].Blocks, h.params.Images)
	assertNoImages(t, h.params.Conversation.Messages)

	h.params.Images = nil
	if _, err := chat(t, h, script(claudecodetest.Turn{Text: "three"})); err != nil {
		t.Fatal(err)
	}
	if rec = takeRecords(t, h); len(rec[0].Blocks) != 1 {
		t.Fatalf("plain turn %+v", rec[0].Blocks)
	}
}
