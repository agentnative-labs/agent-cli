package tui

import (
	"slices"

	tea "charm.land/bubbletea/v2"
)

const (
	keyUp   = "up"
	keyDown = "down"
)

// setFocus moves the keyboard between the input and the agent list.
func (m *Model) setFocus(list bool) {
	m.focusList = list
	if list {
		m.input.Blur()
	} else {
		m.input.Focus()
	}
}

// resetList forgets the selection and the open detail, when a turn starts or on /clear.
func (m *Model) resetList() {
	m.selected, m.detail = "", ""
	m.setFocus(false)
}

// enterList moves focus to the first subagent row when the cursor is on the last input row.
func (m *Model) enterList() bool {
	ids := m.reducer.Subagents()
	info := m.input.LineInfo()
	if len(ids) == 0 || m.input.Line() != m.input.LineCount()-1 || info.RowOffset != info.Height-1 {
		return false
	}
	m.selected = ids[0]
	if m.detail != m.selected {
		m.detail = ""
	}
	m.setFocus(true)
	return true
}

// reconcileList drops a selection and an open detail whose run a finished turn removed.
func (m *Model) reconcileList() {
	ids := m.reducer.Subagents()
	if !slices.Contains(ids, m.detail) {
		m.detail = ""
	}
	if m.selected == "" || slices.Contains(ids, m.selected) {
		return
	}
	if len(ids) == 0 {
		m.selected = ""
		m.setFocus(false)
		return
	}
	m.selected = ids[0]
}

// listKey handles a key while the list has focus and reports whether it consumed it. A
// printable key hands focus back to the input and is left for the textarea to insert.
func (m *Model) listKey(msg tea.KeyPressMsg) bool {
	ids := m.reducer.Subagents()
	i := slices.Index(ids, m.selected)
	if len(ids) == 0 {
		m.setFocus(false)
		return false
	}
	switch msg.String() {
	case keyUp:
		if i <= 0 {
			m.setFocus(false)
		} else {
			m.selected = ids[i-1]
		}
	case keyDown:
		m.selected = ids[min(i+1, len(ids)-1)]
	case keyEnter:
		if m.detail == m.selected {
			m.detail = ""
		} else {
			m.detail = m.selected
		}
	case keyEsc:
		if m.detail != "" {
			m.detail = ""
		} else {
			m.setFocus(false)
		}
	case keyCtrlC, keyCtrlD:
		return false
	default:
		if msg.Text != "" {
			m.setFocus(false)
			return false
		}
	}
	return true
}
