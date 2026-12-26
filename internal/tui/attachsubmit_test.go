package tui

import (
	"bytes"
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/agentnative-labs/agent-cli/internal/clipboard"
	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/session"
)

func threeImages(t *testing.T) (*fakeClipboard, [][]byte) {
	t.Helper()
	data := [][]byte{
		pngBytes(t, 4, 3, color.RGBA{R: 255, A: 255}),
		pngBytes(t, 5, 3, color.RGBA{G: 255, A: 255}),
		pngBytes(t, 6, 3, color.RGBA{B: 255, A: 255}),
	}
	clip := &fakeClipboard{}
	for _, d := range data {
		clip.imgs = append(clip.imgs, clipboard.Image{Data: d})
	}
	return clip, data
}

func (h *harness) attachN(n int) {
	h.t.Helper()
	for range n {
		h.send(keyCtrlVMsg)
		h.settled()
	}
}

func TestPlaceholderNumberingAndClear(t *testing.T) {
	clip, _ := threeImages(t)
	h := attachHarness(t, clip)
	h.attachN(2)
	if h.m.input.Value() != "[Image #1][Image #2]" {
		t.Fatalf("input %q", h.m.input.Value())
	}
	h.m.input.Reset()
	h.paste(commandClear)
	h.send(keyEnterMsg)
	if len(h.m.attach.items) != 0 || h.m.attach.seq != 0 {
		t.Fatalf("clear kept %d attachments, seq %d", len(h.m.attach.items), h.m.attach.seq)
	}
	h.attachN(1)
	if h.m.input.Value() != "[Image #1]" {
		t.Fatalf("numbering after clear: %q", h.m.input.Value())
	}
}

func TestSubmitSendsAttachmentsInTextOrder(t *testing.T) {
	clip, data := threeImages(t)
	sessions := session.Store{Dir: t.TempDir()}
	rec := &session.Recorder{Store: sessions, Session: session.New("/work", testAgent, time.Unix(0, 0)), Now: func() time.Time { return time.Unix(1, 0) }}
	opts := Options{Header: []string{"header"}, Clipboard: clip, ImageDir: filepath.Join(t.TempDir(), "images"), Recorder: rec}
	h := newHarnessWith(t, opts, nil, llmtest.TextReply("seen"))
	h.attachN(3)
	paths := h.attachedPaths()
	// The second placeholder is deleted and the others swap places.
	h.m.input.SetValue("x [Image #3] y [Image #1]")
	h.send(keyEnterMsg)
	h.until("turn end", func() bool { return h.idle() && len(h.srv.Requests()) == 1 })

	lineFor := func(n int, path string) string {
		return fmt.Sprintf("[Image #%d]: %s (shown during this turn only; read the file to see it again)", n, path)
	}
	wantText := "x [Image #3] y [Image #1]\n" + lineFor(3, paths[2]) + "\n" + lineFor(1, paths[0])
	req := h.srv.Requests()[0]
	user := len(req.Messages) - 1
	parts, m := req.Parts[user], req.Messages[user]
	if len(parts) != 3 || parts[0].Text != wantText || parts[1].Type != llm.PartImageURL || len(m.Images) != 2 ||
		!bytes.Equal(m.Images[0].Data, data[2]) || !bytes.Equal(m.Images[1].Data, data[0]) {
		t.Fatalf("user message %+v %+v", m, parts)
	}
	h.wantPrinted(h.m.reducer.userLines("x [Image #3] y [Image #1]")[0],
		indent+fmt.Sprintf("[Image #3] %s 6x3", filepath.Base(paths[2])), indent+fmt.Sprintf("[Image #1] %s 4x3", filepath.Base(paths[0])))
	if h.m.input.Value() != "" || len(h.m.attach.items) != 0 {
		t.Fatalf("after submit: input %q, %d pending", h.m.input.Value(), len(h.m.attach.items))
	}

	msgs := h.m.params.Conversation.Messages
	for _, msg := range msgs {
		if msg.Images != nil || msg.Synthetic {
			t.Fatalf("image left in the conversation: %+v", msg)
		}
	}
	if got := msgs[1]; got.Role != llm.RoleUser || got.Content != wantText {
		t.Fatalf("stored message %+v", got)
	}
	entries, err := os.ReadDir(sessions.Dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("session files %v %v", entries, err)
	}
	stored, _ := os.ReadFile(filepath.Join(sessions.Dir, entries[0].Name()))
	if !strings.Contains(string(stored), "[Image #3]: ") || strings.Contains(string(stored), "data:image") || strings.Contains(string(stored), "iVBOR") {
		t.Fatalf("session file %s", stored)
	}
}

func TestDeletedPlaceholderSendsPlainMessage(t *testing.T) {
	clip, _ := threeImages(t)
	h := attachHarness(t, clip, llmtest.TextReply("ok"))
	h.attachN(1)
	h.m.input.SetValue("never mind")
	h.send(keyEnterMsg)
	h.until("turn end", func() bool { return h.idle() && len(h.srv.Requests()) == 1 })
	req := h.srv.Requests()[0]
	last := len(req.Messages) - 1
	if req.Parts[last] != nil || req.Messages[last].Content != "never mind" || len(h.m.attach.items) != 0 {
		t.Fatalf("message %+v", req.Messages[last])
	}
}

func TestSubmitWaitsForPendingAttachment(t *testing.T) {
	clip, data := threeImages(t)
	clip.gate = make(chan struct{})
	h := attachHarness(t, clip, llmtest.TextReply("ok"))
	h.send(tea.PasteMsg{Content: "hi "})
	h.send(keyCtrlVMsg)
	h.send(keyEnterMsg)
	if h.m.running || len(h.srv.Requests()) != 0 || h.m.input.Value() != "hi " {
		t.Fatalf("submitted before the attachment was ready: running %v input %q", h.m.running, h.m.input.Value())
	}
	close(clip.gate)
	h.until("turn end", func() bool { return h.idle() && len(h.srv.Requests()) == 1 })
	req := h.srv.Requests()[0]
	last := len(req.Messages) - 1
	if !strings.HasPrefix(req.Messages[last].Content, "hi [Image #1]\n[Image #1]: ") || len(req.Messages[last].Images) != 1 || !bytes.Equal(req.Messages[last].Images[0].Data, data[0]) {
		t.Fatalf("message %+v", req.Messages[last])
	}
}

func TestHelpListsAttachKey(t *testing.T) {
	h := newHarness(t)
	h.submit(commandHelp)
	text := strings.Join(plainAll(h.printed), "\n")
	if !strings.Contains(text, keyCtrlV+strings.Repeat(" ", helpNameWidth()-len(keyCtrlV))+columnGap+helpAttach) {
		t.Fatalf("help lacks the attach key:\n%s", text)
	}
}
