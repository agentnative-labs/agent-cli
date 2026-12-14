package tool

import (
	"strings"
	"unicode"

	"charm.land/lipgloss/v2"
)

// LabelMaxWidth is the display width of a subagent task label.
const LabelMaxWidth = 40

const labelEllipsis = "…"

// Label names a delegated task for display: the description when it has text, else the
// prompt's first line, cleaned of control characters and cut to LabelMaxWidth cells.
func Label(description, prompt string) string {
	for _, s := range []string{description, prompt} {
		for line := range strings.SplitSeq(s, "\n") {
			if l := cleanLine(line); l != "" {
				return truncateCells(l, LabelMaxWidth)
			}
		}
	}
	return ""
}

// cleanLine drops control characters (a tab becomes a space) and trims the line.
func cleanLine(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		switch {
		case r == '\t':
			return ' '
		case unicode.IsControl(r):
			return -1
		}
		return r
	}, s))
}

func truncateCells(s string, width int) string {
	if lipgloss.Width(s) <= width {
		return s
	}
	var b strings.Builder
	used := lipgloss.Width(labelEllipsis)
	for _, r := range s {
		w := lipgloss.Width(string(r))
		if used+w > width {
			break
		}
		b.WriteRune(r)
		used += w
	}
	return strings.TrimSpace(b.String()) + labelEllipsis
}
