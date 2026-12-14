package tui

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/semiherdogan/agent-cli/internal/clipboard"
	"github.com/semiherdogan/agent-cli/internal/llmtest"
)

const shortAttachTimeout = 20 * time.Millisecond

// typeText sends one key press per rune, like typing; a paste would be checked as a path.
func (h *harness) typeText(s string) {
	h.t.Helper()
	for _, r := range s {
		h.send(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}

func TestPastedFIFOPathIsTextAndDoesNotBlockUpdate(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "pipe.png")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	h := attachHarness(t, nil)
	returned := make(chan tea.Cmd, 1)
	go func() {
		_, cmd := h.m.Update(tea.PasteMsg{Content: fifo})
		returned <- cmd
	}()
	select {
	case cmd := <-returned:
		h.exec(cmd)
	case <-time.After(waitTimeout):
		t.Fatal("Update blocked on a pasted FIFO path")
	}
	h.settled()
	if h.m.input.Value() != fifo || len(h.m.attach.items) != 0 || len(h.printed) != 1 {
		t.Fatalf("input %q, %d attachments, printed %q", h.m.input.Value(), len(h.m.attach.items), h.printed)
	}
}

func TestPastedTextLandsAtTheCursor(t *testing.T) {
	h := attachHarness(t, nil)
	h.send(tea.PasteMsg{Content: "ab"})
	h.send(tea.KeyPressMsg{Code: tea.KeyLeft})
	h.send(tea.PasteMsg{Content: "/no/such/file.png"})
	h.settled()
	if got := h.m.input.Value(); got != "a/no/such/file.pngb" {
		t.Fatalf("input %q", got)
	}
}

func TestFailedAttachmentCancelsHeldSubmit(t *testing.T) {
	clip := &fakeClipboard{imgs: []clipboard.Image{{Data: []byte("not an image at all")}}, gate: make(chan struct{})}
	h := attachHarness(t, clip, llmtest.TextReply("never"))
	h.send(keyCtrlVMsg)
	h.send(tea.PasteMsg{Content: "hi"})
	h.send(keyEnterMsg)
	close(clip.gate)
	h.settled()
	if h.m.running || len(h.srv.Requests()) != 0 || h.m.input.Value() != "hi" || h.m.attach.submitWhenReady {
		t.Fatalf("running %v, %d requests, input %q", h.m.running, len(h.srv.Requests()), h.m.input.Value())
	}
	h.wantPrinted(warningPrefix + attachFailed + "not a PNG, JPEG, GIF or WebP image")
}

func TestEscCancelsPendingAttachmentAndHeldSubmit(t *testing.T) {
	h := attachHarness(t, &fakeClipboard{block: true}, llmtest.TextReply("ok"))
	h.send(keyCtrlVMsg)
	h.send(tea.PasteMsg{Content: "hi"})
	h.send(keyEnterMsg)
	h.send(keyEscMsg)
	h.settled()
	if h.m.running || len(h.srv.Requests()) != 0 || h.m.input.Value() != "hi" || h.m.attach.pending() || len(h.m.attach.items) != 0 {
		t.Fatalf("running %v, input %q", h.m.running, h.m.input.Value())
	}
	h.wantPrinted(warningPrefix + attachFailed + attachCancelled)
	// The next enter is not swallowed.
	h.send(keyEnterMsg)
	h.until("turn end", func() bool { return h.idle() && len(h.srv.Requests()) == 1 })
}

func TestEscPrecedence(t *testing.T) {
	h := attachHarness(t, &fakeClipboard{block: true}, slowCall("c1"), llmtest.TextReply("after"))
	h.submit("first")
	h.waitSlowTool()
	h.send(keyCtrlVMsg)
	h.m.detail = "a run"
	h.send(keyEscMsg)
	if h.m.detail != "" || !h.m.attach.pending() || !h.m.running {
		t.Fatalf("first esc: detail %q, pending %v, running %v", h.m.detail, h.m.attach.pending(), h.m.running)
	}
	h.send(keyEscMsg)
	if h.m.attach.pending() || !h.m.running {
		t.Fatalf("second esc: pending %v, running %v", h.m.attach.pending(), h.m.running)
	}
	h.settled()
	h.send(keyEscMsg)
	h.until("cancelled turn", h.idle)
}

func TestSlashCommandsRunWhileAttachmentPending(t *testing.T) {
	clip, _ := threeImages(t)
	clip.gate = make(chan struct{})
	h := attachHarness(t, clip, llmtest.TextReply("first"))
	h.submit("first")
	h.until("turn end", h.idle)
	h.send(keyCtrlVMsg)
	h.typeText(commandClear)
	h.send(keyEnterMsg)
	if len(h.m.params.Conversation.Messages) != 0 || h.m.input.Value() != "" || h.m.attach.submitWhenReady {
		t.Fatalf("clear did not run at once: %d messages, input %q", len(h.m.params.Conversation.Messages), h.m.input.Value())
	}
	h.wantPrinted(clearedNotice)
	close(clip.gate)
	h.settled()
	if h.m.input.Value() != "" || len(h.m.attach.items) != 0 || h.m.running || len(h.srv.Requests()) != 1 || len(h.m.params.Conversation.Messages) != 0 {
		t.Fatalf("after the late result: input %q, %d attachments, running %v, %d requests",
			h.m.input.Value(), len(h.m.attach.items), h.m.running, len(h.srv.Requests()))
	}
	h.attachN(1)
	if h.m.input.Value() != "[Image #1]" {
		t.Fatalf("numbering after clear: %q", h.m.input.Value())
	}
}

func TestHelpRunsWhileAttachmentPending(t *testing.T) {
	clip, _ := threeImages(t)
	clip.gate = make(chan struct{})
	h := attachHarness(t, clip)
	h.send(keyCtrlVMsg)
	h.typeText(commandHelp)
	h.send(keyEnterMsg)
	if text := strings.Join(plainAll(h.printed), "\n"); !strings.Contains(text, helpAttach) || h.m.attach.submitWhenReady {
		t.Fatalf("help did not run at once:\n%s", text)
	}
	close(clip.gate)
	h.settled()
	if h.m.input.Value() != "[Image #1]" || h.m.running {
		t.Fatalf("input %q, running %v", h.m.input.Value(), h.m.running)
	}
}

func TestHungAttachmentTimesOutAndReleasesEnter(t *testing.T) {
	h := attachHarness(t, &fakeClipboard{block: true}, llmtest.TextReply("ok"))
	h.m.attach.timeout = shortAttachTimeout
	h.send(keyCtrlVMsg)
	h.send(tea.PasteMsg{Content: "hi"})
	h.send(keyEnterMsg)
	h.settled()
	if h.m.running || h.m.input.Value() != "hi" || len(h.m.attach.items) != 0 {
		t.Fatalf("running %v, input %q", h.m.running, h.m.input.Value())
	}
	h.wantPrinted(warningPrefix + attachFailed + attachTimedOut)
	h.send(keyEnterMsg)
	h.until("turn end", func() bool { return h.idle() && len(h.srv.Requests()) == 1 })
}

func TestClipboardReaderPanicBecomesWarning(t *testing.T) {
	h := attachHarness(t, &fakeClipboard{panicWith: "tiff decoder exploded"})
	h.send(keyCtrlVMsg)
	h.settled()
	h.wantPrinted(warningPrefix + attachFailed + "clipboard reader failed: tiff decoder exploded")
	if h.m.attach.busy != 0 || len(h.m.attach.items) != 0 {
		t.Fatalf("busy %d, %d attachments", h.m.attach.busy, len(h.m.attach.items))
	}
}
