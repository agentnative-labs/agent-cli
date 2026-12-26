package tui

import (
	"context"
	"fmt"

	tea "charm.land/bubbletea/v2"

	"github.com/agentnative-labs/agent-cli/internal/clipboard"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

// attachCmd is the only place that makes a command, so reads, stats and decodes never run
// in Update. The job runs in its own goroutine under a timeout and Esc's cancellation, and
// the command returns when the context ends even if the job ignores it, which is what
// releases the pending state.
func (m *Model) attachCmd(job func(ctx context.Context, dir string) attachedMsg) tea.Cmd {
	parent := m.attach.begin(m.ctx)
	dir, gen, timeout := m.attach.dir, m.attach.gen, m.attach.timeout
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(parent, timeout)
		defer cancel()
		done := make(chan attachedMsg, 1)
		go func() { done <- job(ctx, dir) }()
		var msg attachedMsg
		select {
		case msg = <-done:
		case <-ctx.Done():
			msg = attachedMsg{err: ctx.Err()}
		}
		msg.gen = gen
		return msg
	}
}

func (m *Model) fromClipboard(pass tea.Msg) tea.Cmd {
	clip := m.attach.clip
	return m.attachCmd(func(ctx context.Context, dir string) attachedMsg {
		src, found, err := readClipboard(ctx, clip)
		if err != nil || !found {
			return attachedMsg{err: err, pass: pass}
		}
		if src.Path != "" {
			return processFile(ctx, src.Path)
		}
		return processData(ctx, dir, src.Data)
	})
}

// readClipboard turns a reader panic into an error. On macOS the library decodes TIFF
// clipboard data itself, before any limit of ours applies.
func readClipboard(ctx context.Context, clip clipboard.Reader) (img clipboard.Image, found bool, err error) {
	defer func() {
		if p := recover(); p != nil {
			img, found, err = clipboard.Image{}, false, fmt.Errorf("clipboard reader failed: %v", p)
		}
	}()
	return clip.Image(ctx)
}

// pastedFileJob attaches the pasted path when it is an image file; otherwise the pasted
// text is handed back to be inserted as an ordinary paste. A check that outlives its
// timeout counts as not an image, but a context that ended (Esc, attach timeout) is reported.
func pastedFileJob(content, path string) func(context.Context, string) attachedMsg {
	return func(ctx context.Context, _ string) attachedMsg {
		isImage := isImageFileWithin(ctx, path)
		switch {
		case ctx.Err() != nil:
			return attachedMsg{err: ctx.Err()}
		case !isImage:
			return attachedMsg{pass: tea.PasteMsg{Content: content}}
		}
		return processFile(ctx, path)
	}
}

// isImageFileWithin abandons a check that blocks, such as a stat on a stalled network mount.
func isImageFileWithin(ctx context.Context, path string) bool {
	ctx, cancel := context.WithTimeout(ctx, pasteCheckTimeout)
	defer cancel()
	res := make(chan bool, 1)
	go func() { res <- tool.IsImageFile(path) }()
	select {
	case ok := <-res:
		return ok
	case <-ctx.Done():
		return false
	}
}

func processFile(ctx context.Context, path string) attachedMsg {
	data, err := tool.ReadImageFile(path)
	if err != nil {
		return attachedMsg{err: err}
	}
	img, err := tool.ProcessImage(ctx, path, data)
	return attachedMsg{img: img, found: err == nil, err: err}
}

// processData saves the clipboard image as a file first, so the model can read it again later.
func processData(ctx context.Context, dir string, data []byte) attachedMsg {
	img, err := tool.ProcessImage(ctx, "", data)
	if err != nil {
		return attachedMsg{err: err}
	}
	if img.Path, err = tool.SaveImage(dir, data); err != nil {
		return attachedMsg{err: err}
	}
	return attachedMsg{img: img, found: true}
}
