package tui

import (
	"strings"

	"charm.land/lipgloss/v2"
)

const (
	detailMaxLines = 12

	gutterMark  = "›"
	gutterBlank = "  "
	// gutterWidth is the selection gutter in front of every row.
	gutterWidth = 2

	// detailLead is the stretch of rule kept to the left of the detail title.
	detailLead = 2
	// titlePad is the two spaces around the embedded title.
	titlePad = 2

	hintMore   = "agents"
	hintSelect = "select"
	hintView   = "view"
	hintBack   = "back"
	hintSep    = " · "
)

// keyGlyphs are the arrows shown for the up and down keys.
var keyGlyphs = map[string]string{keyUp: "↑", keyDown: "↓"}

// listVisible is whether the agent list is drawn: while a turn runs, or when the user moved into it.
func (m *Model) listVisible() bool { return m.running || m.focusList }

// hintLine says which keys work: how to reach the list from the input, and what the
// list takes. It is empty when there is no subagent to select.
func (m *Model) hintLine() string {
	switch {
	case m.focusList:
		return dim.Render(fitWidth(m.width, keyGlyphs[keyUp]+"/"+keyGlyphs[keyDown]+" "+hintSelect+hintSep+keyEnter+" "+hintView+hintSep+keyEsc+" "+hintBack))
	case len(m.reducer.Subagents()) > 0:
		return dim.Render(fitWidth(m.width, keyGlyphs[keyDown]+" "+hintMore))
	}
	return ""
}

// listLines is the key hint, the agent list with the selected row marked in the gutter,
// and the activity of the run whose detail is open.
func (m *Model) listLines() []string {
	now := m.clock()
	avail := m.width
	if avail > 0 {
		avail = max(avail-gutterWidth, 1)
	}
	rows := m.reducer.Rows(now, avail)
	out := make([]string, 0, len(rows)+detailMaxLines+2)
	if hint := m.hintLine(); hint != "" {
		out = append(out, hint)
	}
	for _, row := range rows {
		gutter := gutterBlank
		if m.focusList && row.run != "" && row.run == m.selected {
			gutter = styleAccent.Render(gutterMark) + " "
		}
		out = append(out, gutter+row.styled())
	}
	return append(out, m.detailLines()...)
}

// detailLines is a rule titled with the open run's agent and label, and the tail of its
// activity log, each line fitted to the width.
func (m *Model) detailLines() []string {
	run, tail := m.reducer.Detail(m.detail, detailMaxLines)
	if run == nil {
		return nil
	}
	out := []string{detailRule(m.width, run.agent, run.label)}
	for _, line := range tail {
		out = append(out, fitWidth(m.width, indent+line))
	}
	return out
}

// detailRule is a faint rule across the width with "agent · label" embedded near its left end.
func detailRule(width int, agentName, label string) string {
	name, rest := agentName, ""
	if label != "" {
		rest = modelSep + label
	}
	fill := ruleTail
	if width > 0 {
		room := max(width-detailLead-titlePad, 0)
		name = truncate(name, room)
		rest = truncate(rest, room-lipgloss.Width(name))
		fill = max(room-lipgloss.Width(name)-lipgloss.Width(rest), 0)
	}
	lead := strings.Repeat(ruleGlyph, detailLead) + " "
	return dim.Render(lead) + styleAccentFaint.Render(name) + dim.Render(rest+" "+strings.Repeat(ruleGlyph, fill))
}
