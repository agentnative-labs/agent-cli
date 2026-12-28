package tui

import (
	"context"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/session"
)

// slashCommands act on the chat, not on a message, so they never wait for an attachment.
var slashCommands = []string{commandHelp, commandClear, commandQuit, commandReviewed}

// isCommand reports whether text runs as a chat command instead of being sent.
func isCommand(text string) bool {
	_, profile := profileArg(text)
	_, switchAgent := agentArg(text)
	return profile || switchAgent || isSigninCommand(text) || isModelCommand(text) || slices.Contains(slashCommands, text)
}

func (m *Model) submit() tea.Cmd {
	text := strings.TrimSpace(m.input.Value())
	// The text stays in the input; the initial prompt must stay the first message.
	if m.replaying {
		return nil
	}
	command := isCommand(text)
	if refused := m.signinRefusal(text); refused != nil {
		return m.printLines(refused)
	}
	// Checked here, not on the key, so a submit held for an attachment is refused too.
	if !command && (text != "" || m.attach.busy > 0) {
		if refused := m.signin.busyNotice(); refused != nil {
			m.attach.submitWhenReady = false
			return m.printLines(refused)
		}
	}
	if m.running && (text == "" || command && text != commandHelp) {
		// An empty enter sends the queued messages now; commands other than /help wait for the turn.
		if text == "" {
			m.queue.box().RequestInterrupt()
		}
		return nil
	}
	if m.attach.busy > 0 && !command {
		m.attach.submitWhenReady = true
		return nil
	}
	if text == "" {
		return nil
	}
	if command {
		m.input.Reset()
		// A submit held back earlier was for text that is gone now.
		m.attach.submitWhenReady = false
		return m.runCommand(text)
	}
	turn, ok := m.compose(text)
	if !ok {
		return nil
	}
	// An unknown skill keeps the input, so the name can be fixed.
	if notice := m.expandSkill(&turn); notice != nil {
		return m.printLines(notice)
	}
	m.input.Reset()
	m.attach.clearPending()
	if m.running {
		m.enqueue(turn)
		return nil
	}
	return m.startTurn(turn)
}

// userTurn is a message ready to send. text is what the user sees and what titles the
// session; prompt adds the image path lines.
type userTurn struct {
	text, prompt string
	images       []llm.Image
	shown        []string
}

// plainTurn is a message sent as given, such as the initial prompt: it touches no pending attachment.
func plainTurn(text string) userTurn { return userTurn{text: text, prompt: text} }

// compose resolves the placeholders of typed text without consuming them; ok is false when nothing is left to send.
func (m *Model) compose(text string) (userTurn, bool) {
	full := strings.TrimSpace(m.attach.expand(text))
	if full == "" {
		return userTurn{}, false
	}
	// take works on the typed text, so a pasted text cannot name an image; the path lines stay last.
	prompt, images, shown := m.attach.take(text)
	return userTurn{text: full, prompt: full + prompt[len(text):], images: images, shown: shown}, true
}

func (m *Model) runCommand(text string) tea.Cmd {
	if name, ok := profileArg(text); ok {
		return m.printLines(m.profileLines(name))
	}
	if name, ok := agentArg(text); ok {
		return m.printLines(m.agentLines(name))
	}
	if arg, ok := modelArg(text); ok {
		return m.printLines(m.modelLines(arg))
	}
	if isSigninCommand(text) {
		return m.signinCommand(text)
	}
	switch text {
	case commandHelp:
		return m.printLines(helpLines())
	case commandQuit:
		return m.quit()
	case commandReviewed:
		return m.reviewedCommand()
	}
	m.params.Conversation = &agent.Conversation{}
	m.reducer.meter.Usage = nil
	m.title = ""
	m.attach.reset()
	m.reducer.Reset()
	m.resetList()
	return m.printLines(m.resetSession())
}

// resetSession resets the stored session and returns the lines that tell the user.
func (m *Model) resetSession() []string {
	notice := clearedNotice
	if m.recorder == nil {
		return []string{notice}
	}
	id, err := m.recorder.Reset()
	if id != "" {
		notice += newSessionLabel + session.ShortID(id)
	}
	lines := []string{notice}
	if err != nil {
		lines = append(lines, styleWarning.Render(warningPrefix+saveFailed+err.Error()))
	}
	return lines
}

func (m *Model) startTurn(t userTurn) tea.Cmd {
	lines := append(append([]string{""}, m.reducer.userLines(t.text)...), attachmentLines(t.shown)...)
	if m.title == "" {
		m.title = session.Title([]llm.Message{{Role: llm.RoleUser, Content: t.text}})
	}
	m.turn++
	m.frame = 0
	m.running = true
	m.refreshTables()
	m.reducer.StartTurn()
	m.resetList()
	ctx, cancel := context.WithCancel(m.ctx)
	m.cancel = cancel
	params, turn, guard := m.params, m.turn, m.guard
	params.Prompt, params.Images, params.Inbox = t.prompt, t.images, m.queue.open()
	run := func() tea.Msg {
		if !guard.begin() {
			return turnDoneMsg{turn: turn, err: context.Canceled}
		}
		defer guard.end()
		_, err := agent.Run(ctx, params)
		return turnDoneMsg{turn: turn, err: err}
	}
	m.progress = true
	// Sequence, so the working bytes are queued before a fast run can report its end.
	return tea.Sequence(tea.Raw(progressWorking), tea.Batch(m.printLines(lines), run, m.tick()))
}

// escape does one thing per press: cancel a pending attachment and the submit
// waiting for it, else cancel the running turn.
func (m *Model) escape() {
	if m.attach.pending() {
		m.attach.abandon()
		return
	}
	m.cancelTurn()
}
