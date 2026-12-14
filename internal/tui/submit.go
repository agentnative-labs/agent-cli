package tui

import (
	"context"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/semiherdogan/agent-cli/internal/agent"
	"github.com/semiherdogan/agent-cli/internal/llm"
	"github.com/semiherdogan/agent-cli/internal/session"
)

// slashCommands act on the chat, not on a message, so they never wait for an attachment.
var slashCommands = []string{commandHelp, commandClear, commandQuit}

func (m *Model) submit() tea.Cmd {
	text := strings.TrimSpace(m.input.Value())
	if m.running && text != commandHelp {
		return nil
	}
	command := slices.Contains(slashCommands, text)
	if m.attach.busy > 0 && !command {
		m.attach.submitWhenReady = true
		return nil
	}
	if text == "" {
		return nil
	}
	m.input.Reset()
	if command {
		// A submit held back earlier was for text that is gone now.
		m.attach.submitWhenReady = false
		return m.runCommand(text)
	}
	return m.startTurn(text)
}

func (m *Model) runCommand(text string) tea.Cmd {
	switch text {
	case commandHelp:
		return m.printLines(helpLines())
	case commandQuit:
		return m.quit()
	}
	m.params.Conversation = &agent.Conversation{}
	m.reducer.meter.Usage = nil
	m.title = ""
	m.attach.reset()
	m.reducer.Reset()
	m.resetList()
	notice := clearedNotice
	if m.recorder != nil {
		notice += newSessionLabel + session.ShortID(m.recorder.Reset())
	}
	return m.printLines([]string{notice})
}

func (m *Model) startTurn(text string) tea.Cmd {
	prompt, images, shown := m.attach.take(text)
	lines := append(append([]string{""}, userLines(text)...), shown...)
	if m.title == "" {
		m.title = session.Title([]llm.Message{{Role: llm.RoleUser, Content: text}})
	}
	m.turn++
	m.frame = 0
	m.running = true
	m.reducer.StartTurn()
	m.resetList()
	ctx, cancel := context.WithCancel(m.ctx)
	m.cancel = cancel
	params, turn, guard := m.params, m.turn, m.guard
	params.Prompt, params.Images = prompt, images
	run := func() tea.Msg {
		if !guard.begin() {
			return turnDoneMsg{turn: turn, err: context.Canceled}
		}
		defer guard.end()
		_, err := agent.Run(ctx, params)
		return turnDoneMsg{turn: turn, err: err}
	}
	return tea.Batch(m.printLines(lines), run, m.tick())
}

// escape does one thing per press: close the open detail, else cancel a pending
// attachment and the submit waiting for it, else cancel the running turn.
func (m *Model) escape() {
	switch {
	case m.detail != "":
		m.detail = ""
	case m.attach.pending():
		m.attach.abandon()
	default:
		m.cancelTurn()
	}
}
