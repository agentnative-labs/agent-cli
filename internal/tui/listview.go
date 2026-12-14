package tui

import (
	"strings"
	"time"
)

const detailMaxLines = 12

// listVisible is whether the agent list is drawn: while a turn runs, or when the user moved into it.
func (m *Model) listVisible() bool { return m.running || m.focusList }

// listLines is the agent list, finished subagents faint and the selected row marked,
// followed by the activity of the run whose detail is open.
func (m *Model) listLines() []string {
	now := m.clock()
	rows := m.reducer.Rows(now, m.width)
	out := make([]string, 0, len(rows)+detailMaxLines+1)
	for _, row := range rows {
		switch {
		case m.focusList && row.run == m.selected && row.run != "":
			out = append(out, selectedStyle.Render(row.text))
		case row.done:
			out = append(out, dim.Render(row.text))
		default:
			out = append(out, row.styled())
		}
	}
	return append(out, m.detailLines(now)...)
}

// detailLines is a header and the tail of the open run's activity log, each line fitted to the width.
func (m *Model) detailLines(now time.Time) []string {
	run, tail := m.reducer.Detail(m.detail, detailMaxLines)
	if run == nil {
		return nil
	}
	state, total := run.phase, now.Sub(run.start)
	if run.done {
		state, total = finishedLabel+errorSuffix(run.failed), run.total
	}
	parts := []string{styleAccent.Render(run.agent), run.model, state, formatTotal(total), compactCount(run.tokens) + tokensLabel}
	if run.model == "" {
		parts = append(parts[:1], parts[2:]...)
	}
	out := []string{fitWidth(m.width, strings.Join(parts, rightSep))}
	for _, line := range tail {
		out = append(out, fitWidth(m.width, indent+line))
	}
	return out
}
