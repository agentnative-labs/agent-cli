package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
)

// blankLine stands in for an empty line, which the renderer would not print on its own.
const blankLine = " "

// printedMsg acknowledges one print. A print command reaches the event loop through goroutines, so a
// key queued meanwhile can open the full-screen view first; the view waits for every acknowledgement.
// It follows its print in a sequence, so it is handled after the print was written.
type printedMsg struct{}

func printed() tea.Msg { return printedMsg{} }

// printLines sends lines to the terminal scrollback in one write to keep their order. It is the only
// print path: the library writes a print into the alternate screen and loses it, so while the
// full-screen view is shown lines are held in pending and go out with the first print after it.
func (m *Model) printLines(lines []string) tea.Cmd {
	if m.full.on() {
		m.pending = append(m.pending, lines...)
		return nil
	}
	if len(m.pending) > 0 {
		lines, m.pending = append(m.pending, lines...), nil
	}
	if len(lines) == 0 {
		return nil
	}
	s := strings.Join(lines, "\n")
	if s == "" {
		s = blankLine
	}
	m.printing++
	return tea.Sequence(m.print(m.downsample(s)), printed)
}

// downsample adapts styled text to the terminal's colour profile; unlike the live view,
// scrollback lines reach the terminal without Bubble Tea's own conversion.
func (m *Model) downsample(s string) string {
	if m.profile == colorprofile.TrueColor || m.profile == colorprofile.Unknown {
		return s
	}
	var out strings.Builder
	w := &colorprofile.Writer{Forward: &out, Profile: m.profile}
	if _, err := w.WriteString(s); err != nil {
		return s
	}
	return out.String()
}

// hasColor says whether the profile can show a background colour; an unknown profile is treated as full colour.
func hasColor(p colorprofile.Profile) bool {
	return p > colorprofile.ASCII || p == colorprofile.Unknown
}
