package tool

import (
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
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
				return TruncateCells(l, LabelMaxWidth)
			}
		}
	}
	return ""
}

// Bidirectional controls and line or paragraph separators reorder or break a row;
// joiners stay because scripts and emoji sequences need them.
const (
	bidiEmbedFirst   = 0x202a
	bidiEmbedLast    = 0x202e
	bidiIsolateFirst = 0x2066
	bidiIsolateLast  = 0x2069
	lineSeparator    = 0x2028
	paraSeparator    = 0x2029
)

// cleanLine drops control characters, bidirectional controls and separators (a tab becomes a space) and trims the line.
func cleanLine(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		switch {
		case r == '\t':
			return ' '
		case unicode.IsControl(r), isBidiOrSeparator(r):
			return -1
		}
		return r
	}, s))
}

func isBidiOrSeparator(r rune) bool {
	return (r >= bidiEmbedFirst && r <= bidiEmbedLast) || (r >= bidiIsolateFirst && r <= bidiIsolateLast) || r == lineSeparator || r == paraSeparator
}

// TruncateCells cuts s to width display cells, ending in an ellipsis when it was cut.
func TruncateCells(s string, width int) string {
	if ansi.StringWidth(s) <= width {
		return s
	}
	return strings.TrimSpace(ansi.Truncate(s, width-ansi.StringWidth(labelEllipsis), "")) + labelEllipsis
}
