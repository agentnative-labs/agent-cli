package tui

import (
	"slices"

	tea "charm.land/bubbletea/v2"
)

const (
	keyUp   = "up"
	keyDown = "down"
)

// resetList forgets the selection when a turn starts or on /clear. Either can run while the full-screen
// view is shown, from a submit held back for an attachment that completes then; the view is left and
// the caller's print flushes what it held back.
func (m *Model) resetList() {
	m.selected, m.full.run = "", ""
	m.setFocus(false)
}

// setFocus moves the keyboard between the input and the agent list.
func (m *Model) setFocus(list bool) {
	m.focusList = list
	if list {
		m.input.Blur()
	} else {
		m.input.Focus()
	}
}

// enterList moves focus to the first subagent row when the cursor is on the last input row.
func (m *Model) enterList() bool {
	ids := m.reducer.Subagents()
	info := m.input.LineInfo()
	if len(ids) == 0 || m.input.Line() != m.input.LineCount()-1 || info.RowOffset != info.Height-1 {
		return false
	}
	m.selected = ids[0]
	m.setFocus(true)
	return true
}

// reconcileList drops a selection and the full-screen view of a run that a finished turn removed.
func (m *Model) reconcileList() {
	ids := m.reducer.Subagents()
	if !slices.Contains(ids, m.full.run) {
		m.full.run = ""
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
		if i >= 0 && m.full.fits() {
			m.showRun(m.selected)
		}
	case keyEsc:
		m.setFocus(false)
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
