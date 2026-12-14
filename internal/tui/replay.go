package tui

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/semiherdogan/agent-cli/internal/llm"
	"github.com/semiherdogan/agent-cli/internal/tool"
)

const (
	replayMaxMessages = 200
	// replayWidthWait bounds the wait for the first window size, after which the replay is printed unwrapped.
	replayWidthWait = 200 * time.Millisecond
	resumedLabel    = "resumed"
	omittedFormat   = "%d earlier messages not shown"
)

// replayWaitMsg ends the wait for the terminal size and colour profile.
type replayWaitMsg struct{}

func replayWait() tea.Cmd {
	return tea.Tick(replayWidthWait, func(time.Time) tea.Msg { return replayWaitMsg{} })
}

// replayIfReady replays once both the size and the colour profile have arrived; the two come from separate goroutines.
func (m *Model) replayIfReady() tea.Cmd {
	if m.sized && m.profiled {
		return m.replay()
	}
	return nil
}

// replay prints the header and the stored conversation in one write, so nothing can land between
// them, then starts the initial prompt that waited for it.
func (m *Model) replay() tea.Cmd {
	if !m.replaying {
		return nil
	}
	m.replaying = false
	printed := m.printLines(append(slices.Clone(m.header), m.replayLines()...))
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
		return append(out, userLines(sanitize(msg.Content))...)
	case msg.Role != llm.RoleAssistant:
		return out
	}
	if msg.Content != "" {
		out = r.endMessage(r.commitText(strings.Split(sanitize(msg.Content), "\n"), out))
	}
	for _, c := range msg.ToolCalls {
		summary := tool.Summary(c.Function.Name, json.RawMessage(c.Function.Arguments))
		out = r.blockLine(faintLine(toolHead(sanitize(c.Function.Name), sanitize(summary)), false), out)
	}
	return out
}
