package tui

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/agentnative-labs/agent-cli/internal/clipboard"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

var keyCtrlVMsg = tea.KeyPressMsg{Code: 'v', Mod: tea.ModCtrl}

// fakeClipboard holds what the user "copied"; tests never read the real one.
type fakeClipboard struct {
	mu    sync.Mutex
	imgs  []clipboard.Image
	err   error
	reads int
	// gate, when set, holds every read until it is closed.
	gate chan struct{}
	// block holds every read until its context ends; panicWith makes it panic.
	block     bool
	panicWith any
}

func (f *fakeClipboard) Image(ctx context.Context) (clipboard.Image, bool, error) {
	if f.gate != nil {
		<-f.gate
	}
	if f.block {
		<-ctx.Done()
		return clipboard.Image{}, false, ctx.Err()
	}
	if f.panicWith != nil {
		panic(f.panicWith)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	if f.err != nil || len(f.imgs) == 0 {
		return clipboard.Image{}, false, f.err
	}
	img := f.imgs[0]
	if len(f.imgs) > 1 {
		f.imgs = f.imgs[1:]
	}
	return img, true, nil
}

func (f *fakeClipboard) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads
}

func pngBytes(t *testing.T, w, h int, c color.Color) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), &image.Uniform{C: c}, image.Point{}, draw.Src)
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func attachHarness(t *testing.T, clip *fakeClipboard, script ...llmtest.Handler) *harness {
	t.Helper()
	opts := Options{Header: []string{"header"}, ImageDir: filepath.Join(t.TempDir(), "images")}
	if clip != nil {
		opts.Clipboard = clip
	}
	return newHarnessWith(t, opts, nil, script...)
}

func (h *harness) settled() {
	h.t.Helper()
	h.until("attachments", func() bool { return h.m.attach.busy == 0 })
}

func (h *harness) attachedPaths() []string {
	var out []string
	for _, a := range h.m.attach.items {
		out = append(out, a.img.Path)
	}
	return out
}

func TestCtrlVAttachesClipboardImage(t *testing.T) {
	data := pngBytes(t, 4, 3, color.RGBA{R: 255, A: 255})
	clip := &fakeClipboard{imgs: []clipboard.Image{{Data: data}}}
	h := attachHarness(t, clip)
	h.send(tea.PasteMsg{Content: "see "})
	h.send(keyCtrlVMsg)
	h.settled()
	if got := h.m.input.Value(); got != "see [Image #1]" {
		t.Fatalf("input %q", got)
	}
	paths := h.attachedPaths()
	if len(paths) != 1 {
		t.Fatalf("attachments %v", paths)
	}
	fi, err := os.Stat(paths[0])
	if err != nil || fi.Mode().Perm() != 0o600 || filepath.Dir(paths[0]) != h.m.attach.dir {
		t.Fatalf("saved file %v %v", fi, err)
	}
	if got, _ := os.ReadFile(paths[0]); !bytes.Equal(got, data) || tool.SniffImage(got) != tool.MIMEPNG {
		t.Fatal("saved file is not the clipboard image")
	}
	if len(h.printed) != 1 {
		t.Fatalf("unexpected output %q", h.printed)
	}
}

func TestCtrlVWithoutImageReachesInput(t *testing.T) {
	clip := &fakeClipboard{}
	h := attachHarness(t, clip)
	// The textarea's own paste would read the real clipboard, so its binding moves aside
	// and ctrl+v is bound to a harmless edit that shows the key arrived.
	h.m.input.KeyMap.Paste = key.NewBinding(key.WithKeys("f12"))
	h.m.input.KeyMap.DeleteCharacterBackward = key.NewBinding(key.WithKeys(keyCtrlV))
	h.send(tea.PasteMsg{Content: "ab"})
	h.send(keyCtrlVMsg)
	h.settled()
	if got := h.m.input.Value(); got != "a" || clip.count() != 1 || len(h.m.attach.items) != 0 || len(h.printed) != 1 {
		t.Fatalf("input %q, %d reads, %d attachments, printed %q", got, clip.count(), len(h.m.attach.items), h.printed)
	}
}

func TestCtrlVWithoutClipboardSupport(t *testing.T) {
	for name, clip := range map[string]*fakeClipboard{"unsupported": {err: clipboard.ErrUnsupported}, "none": nil} {
		t.Run(name, func(t *testing.T) {
			h := attachHarness(t, clip)
			h.m.input.KeyMap.Paste = key.NewBinding(key.WithKeys("f12"))
			h.m.input.KeyMap.DeleteCharacterBackward = key.NewBinding(key.WithKeys(keyCtrlV))
			h.send(tea.PasteMsg{Content: "ab"})
			h.send(keyCtrlVMsg)
			h.settled()
			if got := h.m.input.Value(); got != "a" || len(h.printed) != 1 {
				t.Fatalf("input %q printed %q", got, h.printed)
			}
		})
	}
}

func TestEmptyPasteReadsClipboard(t *testing.T) {
	clip := &fakeClipboard{imgs: []clipboard.Image{{Data: pngBytes(t, 2, 2, color.White)}}}
	h := attachHarness(t, clip)
	h.send(tea.PasteMsg{})
	h.settled()
	if h.m.input.Value() != "[Image #1]" {
		t.Fatalf("input %q", h.m.input.Value())
	}

	empty := &fakeClipboard{}
	h = attachHarness(t, empty)
	h.send(tea.PasteMsg{})
	h.settled()
	if h.m.input.Value() != "" || empty.count() != 1 || len(h.printed) != 1 {
		t.Fatalf("input %q reads %d printed %q", h.m.input.Value(), empty.count(), h.printed)
	}
}

func TestCopiedImageFileIsAttachedAsFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shot.png")
	if err := os.WriteFile(path, pngBytes(t, 5, 5, color.White), 0o644); err != nil {
		t.Fatal(err)
	}
	h := attachHarness(t, &fakeClipboard{imgs: []clipboard.Image{{Path: path}}})
	h.send(keyCtrlVMsg)
	h.settled()
	if got := h.attachedPaths(); len(got) != 1 || got[0] != path {
		t.Fatalf("attachments %v", got)
	}
	if entries, _ := os.ReadDir(h.m.attach.dir); len(entries) != 0 {
		t.Fatalf("a copied file was saved again: %v", entries)
	}
}

func TestProcessingFailureWarns(t *testing.T) {
	clip := &fakeClipboard{imgs: []clipboard.Image{{Data: []byte("not an image at all")}}}
	h := attachHarness(t, clip)
	h.send(keyCtrlVMsg)
	h.settled()
	if h.m.input.Value() != "" || len(h.m.attach.items) != 0 || h.m.attach.seq != 0 {
		t.Fatalf("input %q, %d attachments", h.m.input.Value(), len(h.m.attach.items))
	}
	warnings := 0
	for _, line := range plainAll(h.printed) {
		if strings.HasPrefix(line, warningPrefix+attachFailed) && strings.Contains(line, tool.ErrNotImage.Error()) {
			warnings++
		}
	}
	if warnings != 1 {
		t.Fatalf("printed %q", h.printed)
	}

	// A clipboard that cannot be read warns too, once, and the key still reaches the input.
	h = attachHarness(t, &fakeClipboard{err: errors.New("pasteboard busy")})
	h.m.input.KeyMap.Paste = key.NewBinding(key.WithKeys("f12"))
	h.send(keyCtrlVMsg)
	h.settled()
	h.wantPrinted(warningPrefix + attachFailed + "pasteboard busy")
}

func TestAttachWhileTurnRunning(t *testing.T) {
	clip := &fakeClipboard{imgs: []clipboard.Image{{Data: pngBytes(t, 2, 2, color.White)}}}
	h := attachHarness(t, clip, slowCall("c1"), llmtest.TextReply("after"))
	h.submit("first")
	h.waitSlowTool()
	h.send(keyCtrlVMsg)
	h.settled()
	if !h.m.running || h.m.input.Value() != "[Image #1]" || len(h.m.attach.items) != 1 {
		t.Fatalf("running %v input %q", h.m.running, h.m.input.Value())
	}
	// The next message takes the attachment once the turn is over.
	h.send(keyEscMsg)
	h.until("cancelled turn", h.idle)
	h.send(keyEnterMsg)
	h.until("second turn", h.idle)
	reqs := h.srv.Requests()
	if last := reqs[len(reqs)-1]; len(last.Messages[len(last.Messages)-1].Images) != 1 {
		t.Fatalf("attachment not sent with the next message: %+v", last.Messages)
	}
}
