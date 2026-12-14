package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
)

// blankLine stands in for an empty line, which the renderer would not print on its own.
const blankLine = " "

// printLines sends lines to the terminal scrollback in one write to keep their order.
func (m *Model) printLines(lines []string) tea.Cmd {
	if len(lines) == 0 {
		return nil
	}
	s := strings.Join(lines, "\n")
	if s == "" {
		s = blankLine
	}
	return m.print(m.downsample(s))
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
