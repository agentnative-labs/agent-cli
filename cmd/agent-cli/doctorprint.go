package main

import (
	"fmt"
	"io"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

const noteOpen = " ("

// statusColors use the basic palette so the terminal theme picks the shade.
var statusColors = map[string]ansi.BasicColor{
	statusOK:      ansi.Green,
	statusMissing: ansi.Yellow,
	statusProblem: ansi.Red,
}

const envNoColor = "NO_COLOR"

// colorAllowed applies no-color.org: any non-empty NO_COLOR disables colour, which colorprofile alone
// does not do because it parses the value as a boolean.
func colorAllowed(profile colorprofile.Profile, getenv func(string) string) bool {
	return profile >= colorprofile.ANSI && getenv(envNoColor) == ""
}

// detectColor allows colour when the writer supports at least ANSI colours and NO_COLOR is empty.
func detectColor(w io.Writer) bool {
	return colorAllowed(colorprofile.Detect(w, os.Environ()), os.Getenv)
}

// plainCell replaces control characters (tab, newline, ESC) with spaces so a cell cannot break the layout or inject terminal sequences.
func plainCell(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}

// paint colours s as the given status; plain output skips styling entirely so it stays byte for byte unchanged.
func paint(color bool, status, s string) string {
	if !color {
		return s
	}
	return ansi.NewStyle().ForegroundColor(statusColors[status]).Styled(s)
}

// fainten dims a trailing parenthesised note such as "(needed for ...)".
func fainten(color bool, detail string) string {
	i := strings.LastIndex(detail, noteOpen)
	if !color || i < 0 || !strings.HasSuffix(detail, ")") {
		return detail
	}
	return detail[:i+1] + ansi.NewStyle().Faint().Styled(detail[i+1:])
}

// print pads on the plain text, because escape sequences would otherwise count towards the column width.
func (r *report) print(w io.Writer, color bool) {
	counts := map[string]int{}
	var statusW, itemW int
	rows := make([]check, len(r.checks))
	for i, c := range r.checks {
		rows[i] = check{c.status, plainCell(c.item), plainCell(c.detail)}
		statusW = max(statusW, utf8.RuneCountInString(c.status))
		itemW = max(itemW, utf8.RuneCountInString(rows[i].item))
	}
	statusW += doctorPadding
	itemW += doctorPadding
	for _, c := range rows {
		counts[c.status]++
		_, _ = fmt.Fprintf(w, "%s%s%s%s%s\n",
			paint(color, c.status, c.status), strings.Repeat(" ", statusW-utf8.RuneCountInString(c.status)),
			c.item, strings.Repeat(" ", itemW-utf8.RuneCountInString(c.item)),
			fainten(color, c.detail))
	}
	_, _ = fmt.Fprintf(w, "summary: %s, %s, %s\n",
		count(color, counts, statusOK), count(color, counts, statusMissing), count(color, counts, statusProblem))
}

// count leaves a zero plain so only counts that need attention stand out.
func count(color bool, counts map[string]int, status string) string {
	text := fmt.Sprintf("%d %s", counts[status], status)
	if counts[status] == 0 {
		return text
	}
	return paint(color, status, text)
}
