package tui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/semiherdogan/agent-cli/internal/clipboard"
	"github.com/semiherdogan/agent-cli/internal/llm"
	"github.com/semiherdogan/agent-cli/internal/tool"
)

const (
	keyCtrlV = "ctrl+v"

	placeholderFormat = "[Image #%d]"
	// pathLineFormat is appended to the message text, one line per image, so the model can read the file later.
	pathLineFormat = "%s: %s (shown during this turn only; read the file to see it again)"
	// shownLineFormat is the faint scrollback line under the user's message: placeholder, name, size.
	shownLineFormat = "%s %s %dx%d"
	attachFailed    = "image not attached: "
	attachTimedOut  = "timed out"
	attachCancelled = "cancelled"

	// attachTimeout bounds one attach command, so a hung clipboard or file cannot hold the pending state for good.
	attachTimeout = 15 * time.Second
	// pasteCheckTimeout bounds the stat and sniff that decide whether a pasted path is an image.
	pasteCheckTimeout = 2 * time.Second
)

// attachment is one image in the input, referenced by its placeholder in the text.
type attachment struct {
	placeholder string
	img         tool.Image
}

// attachState holds the pending attachments of the message being typed.
type attachState struct {
	clip    clipboard.Reader
	dir     string
	timeout time.Duration
	// items are in the order they were attached; seq numbers the placeholders.
	items []attachment
	seq   int
	// texts and textSeq are the same for collapsed pastes, numbered apart from images.
	texts   []pastedText
	textSeq int
	// busy counts commands in flight; a submit waits for them so no attachment is missed.
	busy            int
	submitWhenReady bool
	// gen changes on /clear; a result from an older generation is dropped.
	gen int
	// ctx is shared by the commands in flight and cancel ends them all (Esc); nil when none can be cancelled.
	ctx    context.Context
	cancel context.CancelFunc
}

func (s *attachState) reset() {
	s.items, s.seq = nil, 0
	s.texts, s.textSeq = nil, 0
	s.gen++
}

// begin counts a command in flight and returns the context it runs under.
func (s *attachState) begin(parent context.Context) context.Context {
	s.busy++
	if s.ctx == nil {
		s.ctx, s.cancel = context.WithCancel(parent)
	}
	return s.ctx
}

func (s *attachState) finish() {
	if s.busy--; s.busy == 0 {
		s.cancelPending()
	}
}

func (s *attachState) cancelPending() {
	if s.cancel != nil {
		s.cancel()
	}
	s.ctx, s.cancel = nil, nil
}

// pending reports whether Esc has an attachment or a held-back submit to cancel.
func (s *attachState) pending() bool {
	return s.ctx != nil || s.submitWhenReady
}

func (s *attachState) abandon() {
	s.cancelPending()
	s.submitWhenReady = false
}

// attachedMsg is the result of one attach command.
type attachedMsg struct {
	img   tool.Image
	found bool
	err   error
	gen   int
	// pass is handed to the input when nothing was attached, so a plain ctrl+v still pastes text.
	pass tea.Msg
}

// ctrlV starts an attach from the clipboard; without a clipboard the key is the input's.
func (m *Model) ctrlV(msg tea.KeyPressMsg) (tea.Cmd, bool) {
	if msg.String() != keyCtrlV || m.attach.clip == nil {
		return nil, false
	}
	m.setFocus(false)
	return m.fromClipboard(msg), true
}

// pasteAttach handles the two pastes that may attach an image: an empty one and one that
// has the shape of a single absolute path. Only cheap string checks run here; whether the
// path is an image is decided in the command, which hands the text back when it is not.
func (m *Model) pasteAttach(content string) (tea.Cmd, bool) {
	if content == "" && m.attach.clip != nil {
		m.setFocus(false)
		return m.fromClipboard(nil), true
	}
	if path, ok := pastedPath(content); ok {
		m.setFocus(false)
		return m.attachCmd(pastedFileJob(content, path)), true
	}
	return nil, false
}

// attached applies the result of an attach command and then runs a submit that was held back.
func (m *Model) attached(msg attachedMsg) tea.Cmd {
	m.attach.finish()
	var cmds []tea.Cmd
	if msg.gen == m.attach.gen {
		cmds = m.applyAttached(msg)
	}
	if m.attach.busy == 0 && m.attach.submitWhenReady {
		m.attach.submitWhenReady = false
		cmds = append(cmds, m.submit())
	}
	return tea.Batch(cmds...)
}

// applyAttached inserts a placeholder at the cursor, or shows a warning and drops a held-back submit, or hands over the held key or text.
func (m *Model) applyAttached(msg attachedMsg) []tea.Cmd {
	var cmds []tea.Cmd
	if msg.found {
		m.attach.seq++
		a := attachment{placeholder: fmt.Sprintf(placeholderFormat, m.attach.seq), img: msg.img}
		m.attach.items = append(m.attach.items, a)
		m.input.InsertString(a.placeholder)
	}
	if msg.err != nil && !errors.Is(msg.err, clipboard.ErrUnsupported) {
		m.attach.submitWhenReady = false
		cmds = append(cmds, m.printLines([]string{styleWarning.Render(warningPrefix + attachFailed + attachReason(msg.err))}))
	}
	if !msg.found && msg.pass != nil {
		if paste, isPaste := msg.pass.(tea.PasteMsg); isPaste {
			if m.focusList {
				m.setFocus(false)
			}
			return append(cmds, m.pasteText(paste.Content))
		}
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg.pass)
		cmds = append(cmds, cmd)
	}
	return cmds
}

func attachReason(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return attachTimedOut
	case errors.Is(err, context.Canceled):
		return attachCancelled
	}
	return sanitize(err.Error())
}

// clearPending drops the images and pasted texts once a message is sent.
func (s *attachState) clearPending() {
	s.items, s.texts = nil, nil
}

// take selects the attachments for a message without consuming them: those whose placeholder is still in text,
// in the order they appear there. It returns the prompt (text plus one path line per
// image), the images and the faint lines for the scrollback.
func (s *attachState) take(text string) (string, []llm.Image, []string) {
	type hit struct {
		pos int
		a   attachment
	}
	var hits []hit
	for _, a := range s.items {
		if pos := strings.Index(text, a.placeholder); pos >= 0 {
			hits = append(hits, hit{pos, a})
		}
	}
	slices.SortStableFunc(hits, func(x, y hit) int { return x.pos - y.pos })
	prompt := text
	var images []llm.Image
	var shown []string
	for _, h := range hits {
		prompt += "\n" + fmt.Sprintf(pathLineFormat, h.a.placeholder, h.a.img.Path)
		images = append(images, llm.Image{MIME: h.a.img.MIME, Data: h.a.img.Data})
		line := fmt.Sprintf(shownLineFormat, h.a.placeholder, sanitize(filepath.Base(h.a.img.Path)), h.a.img.Width, h.a.img.Height)
		shown = append(shown, dim.Render(indent+line))
	}
	return prompt, images, shown
}
