package tui

import (
	"context"
	"fmt"

	tea "charm.land/bubbletea/v2"

	"github.com/agentnative-labs/agent-cli/internal/agent"
)

const (
	commandReviewed = "/reviewed"
	helpReviewed    = "accept the current changes as reviewed (moves the review baseline)"
	reviewedMarked  = "marked %d changed files as reviewed"
	reviewedNothing = "nothing to mark"
)

type reviewedMsg struct {
	n   int
	err error
}

// reviewedCommand moves the review baseline in a command, since a snapshot runs git and
// can take seconds; the run guard keeps the program from exiting under a ref update.
func (m *Model) reviewedCommand() tea.Cmd {
	ctx, guard, tools := m.ctx, m.guard, m.params.Tools
	return func() tea.Msg {
		if !guard.begin() {
			return reviewedMsg{err: context.Canceled}
		}
		defer guard.end()
		n, err := agent.MarkReviewed(ctx, tools)
		return reviewedMsg{n: n, err: err}
	}
}

func reviewedLines(msg reviewedMsg) []string {
	switch {
	case msg.err != nil:
		return warningLines(msg.err)
	case msg.n == 0:
		return notice(reviewedNothing)
	}
	return notice(fmt.Sprintf(reviewedMarked, msg.n))
}
