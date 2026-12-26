package tui

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

const (
	replayMaxMessages = 200
	// replayWidthWait bounds the wait for the first window size, colour profile and background colour.
	replayWidthWait = 200 * time.Millisecond
	resumedLabel    = "resumed"
	omittedFormat   = "%d earlier messages not shown"
)

// replayWaitMsg ends the wait for the terminal size and colour profile.
type replayWaitMsg struct{}

func replayWait() tea.Cmd {
	return tea.Tick(replayWidthWait, func(time.Time) tea.Msg { return replayWaitMsg{} })
}

// replayIfReady replays once the size, the colour profile and the background colour have arrived; they come from separate goroutines.
func (m *Model) replayIfReady() tea.Cmd {
	if m.sized && m.profiled && m.backgrounded {
		return m.replay()
	}
	return nil
}

// replay prints the header and the stored conversation in one write, so nothing can land between
// them, then starts the initial prompt that waited for it. Without a conversation it is the
// release of a new session's initial prompt, which needs the terminal width for its block.
func (m *Model) replay() tea.Cmd {
	if !m.replaying {
		return nil
	}
	m.replaying = false
	lines := slices.Clone(m.header)
	if len(m.params.Conversation.Messages) > 0 {
		lines = append(lines, m.replayLines()...)
	}
	printed := m.printLines(lines)
	if m.prompt == "" {
		return printed
	}
	return tea.Sequence(printed, m.startTurn(plainTurn(m.prompt)))
}

// replayLines renders the last replayMaxMessages stored messages through the live rendering
// functions, then a separator. The reducer's spacing state is reset so the next turn starts clean.
func (m *Model) replayLines() []string {
	msgs := m.params.Conversation.Messages
	var out []string
	if n := len(msgs) - replayMaxMessages; n > 0 {
		out = append(out, dim.Render(fmt.Sprintf(omittedFormat, n)), "")
		msgs = msgs[n:]
	}
	for _, msg := range msgs {
		out = m.reducer.replayMessage(msg, out)
	}
	m.reducer.last, m.reducer.msg = blockNone, message{}
	return append(out, rule(m.width, resumedLabel))
}

func (r *Reducer) replayMessage(msg llm.Message, out []string) []string {
	switch {
	case msg.Role == llm.RoleUser && !msg.Synthetic && msg.Content != "":
		r.last = blockNone
		if len(out) == 0 || out[len(out)-1] != "" {
			out = append(out, "")
		}
		return append(out, r.userLines(sanitize(skillShortForm(msg.Content)))...)
	case msg.Role != llm.RoleAssistant:
		return out
	}
	if msg.Content != "" {
		out = r.endMessage(r.commitText(strings.Split(sanitize(msg.Content), "\n"), out))
	}
	for _, c := range msg.ToolCalls {
		summary := tool.Summary(c.Function.Name, json.RawMessage(c.Function.Arguments))
		out = r.blockLine(r.dirs.newToolEntry(c.Function.Name, summary, 0, false).render(), out)
	}
	return out
}
