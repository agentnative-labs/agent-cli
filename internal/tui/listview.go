package tui

const (
	hintMore   = "agents"
	hintSelect = "select"
	hintView   = "view"
	hintBack   = "back"
)

// keyGlyphs are the arrows shown for the arrow keys.
var keyGlyphs = map[string]string{keyUp: "↑", keyDown: "↓", keyLeft: "←", keyRight: "→"}

// listVisible is whether the agent list is drawn: while a turn runs, or when the user moved into it.
func (m *Model) listVisible() bool { return m.running || m.focusList }

// hintLine says which keys work: how to reach the list from the input, and what the
// list takes. It is empty when there is no subagent to select.
func (m *Model) hintLine() string {
	switch {
	case m.focusList:
		return dim.Render(fitWidth(m.width, keyGlyphs[keyUp]+"/"+keyGlyphs[keyDown]+" "+hintSelect+separator+keyEnter+" "+hintView+separator+keyEsc+" "+hintBack))
	case len(m.reducer.Subagents()) > 0:
		return dim.Render(fitWidth(m.width, keyGlyphs[keyDown]+" "+hintMore))
	}
	return ""
}

// listLines is the key hint and the agent list with the selected row marked in the gutter.
func (m *Model) listLines() []string {
	now := m.clock()
	avail := m.width
	if avail > 0 {
		avail = max(avail-promptWidth, 1)
	}
	rows := m.reducer.Rows(now, avail)
	out := make([]string, 0, len(rows)+1)
	if hint := m.hintLine(); hint != "" {
		out = append(out, hint)
	}
	for _, row := range rows {
		gutter := selectionGutter(m.focusList && row.run != "" && row.run == m.selected)
		out = append(out, gutter+row.styled())
	}
	return out
}

// selectionGutter marks the selected row of the agent list and of the completion menu.
func selectionGutter(selected bool) string {
	if selected {
		return styleAccent.Render(promptGlyph) + " "
	}
	return promptIndent
}
