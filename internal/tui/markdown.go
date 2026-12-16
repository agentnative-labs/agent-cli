package tui

import (
	"strings"

	"charm.land/lipgloss/v2"
)

const (
	quoteMarker    = ">"
	maxQuoteIndent = 3
	quoteSep       = " "
	// codeDelimiters is the opening and closing backtick of a code span; escapeLen a backslash and the byte it escapes.
	codeDelimiters  = 2
	codeMarkerLen   = 1
	escapeLen       = 2
	fenceMarker     = "```"
	minFenceLen     = len(fenceMarker)
	codeMarker      = '`'
	escapeMarker    = '\\'
	headingMarker   = "#"
	headingSep      = " "
	headingMaxLevel = 6
	boldStars       = "**"
	boldMarkerLen   = 2
)

// renderMarkdown styles one committed line of the primary's text. fence is the backtick count
// of the fenced block the line is in, 0 outside one; the returned state is for the next line,
// and show is false for the fence lines themselves.
func renderMarkdown(line string, fence int) (out string, inFence int, show bool) {
	if fence == 0 {
		// A quote line is never a fence line, so a fence opened inside a quote is not supported.
		if quoted, ok := stripQuote(line); ok {
			// Whitespace after the marker is a blank row, like a lone marker, so the callers collapse it.
			if strings.TrimSpace(quoted) == "" {
				return "", 0, true
			}
			return textLine(quoted, true), 0, true
		}
	}
	n, rest := fenceRun(line)
	switch {
	case fence > 0 && n >= fence && strings.Trim(rest, " ") == "":
		return "", 0, false
	case fence == 0 && n >= minFenceLen && !strings.ContainsRune(rest, codeMarker):
		return "", n, false
	case fence > 0:
		return styleCode.Render(line), fence, true
	}
	return textLine(line, false), 0, true
}

// textLine renders a heading or an ordinary line. faint is applied to every piece, because a
// reset after a bold or code span would end an outer faint style.
func textLine(line string, faint bool) string {
	if isHeading(line) {
		return inline(strings.TrimPrefix(strings.TrimLeft(line, headingMarker), headingSep), emphasis{bold: true, faint: faint})
	}
	return inline(line, emphasis{faint: faint})
}

// stripQuote removes the quote markers of a block quote line, each with one optional space after it.
// The marker may follow at most maxQuoteIndent spaces; the text is not shifted or decorated, so a
// copy from the terminal is clean.
func stripQuote(line string) (string, bool) {
	rest := strings.TrimLeft(line, " ")
	if len(line)-len(rest) > maxQuoteIndent || !strings.HasPrefix(rest, quoteMarker) {
		return "", false
	}
	for strings.HasPrefix(rest, quoteMarker) {
		rest = strings.TrimPrefix(rest, quoteMarker)
		inner := strings.TrimLeft(rest, " ")
		if len(rest)-len(inner) <= maxQuoteIndent && strings.HasPrefix(inner, quoteMarker) {
			rest = inner
			continue
		}
		rest = strings.TrimPrefix(rest, quoteSep)
	}
	return rest, true
}

// emphasis is the style of the text around a span.
type emphasis struct{ bold, faint bool }

func (e emphasis) apply(base lipgloss.Style) lipgloss.Style {
	return base.Bold(e.bold).Faint(e.faint)
}

// fenceRun is the length of the backtick run that starts the line after optional spaces, and what follows it.
func fenceRun(line string) (n int, rest string) {
	trimmed := strings.TrimLeft(line, " ")
	rest = strings.TrimLeft(trimmed, string(codeMarker))
	return len(trimmed) - len(rest), rest
}

func isBlank(b byte) bool { return b == ' ' || b == '\t' }

func isHeading(line string) bool {
	rest := strings.TrimLeft(line, headingMarker)
	n := len(line) - len(rest)
	return n > 0 && n <= headingMaxLevel && strings.HasPrefix(rest, headingSep)
}

// inline applies code spans and bold. Anything it cannot pair stays literal.
func inline(s string, e emphasis) string {
	var out, plain strings.Builder
	flush := func() {
		if plain.Len() == 0 {
			return
		}
		if e != (emphasis{}) {
			out.WriteString(e.apply(literal).Render(plain.String()))
		} else {
			out.WriteString(plain.String())
		}
		plain.Reset()
	}
	for i := 0; i < len(s); {
		if styled, n := span(s[i:], e); n > 0 {
			flush()
			out.WriteString(styled)
			i += n
			continue
		}
		n := 1
		if s[i] == escapeMarker && i+1 < len(s) {
			n = escapeLen
		}
		plain.WriteString(s[i : i+n])
		i += n
	}
	flush()
	return out.String()
}

// span renders a code span or a bold span at the start of s and returns the bytes it used, or 0.
func span(s string, e emphasis) (string, int) {
	if s[0] == codeMarker {
		if j := strings.IndexByte(s[codeMarkerLen:], codeMarker); j > 0 {
			code := emphasis{faint: e.faint}.apply(styleCode)
			return code.Render(s[codeMarkerLen : codeMarkerLen+j]), j + codeDelimiters
		}
		return "", 0
	}
	if !strings.HasPrefix(s, boldStars) {
		return "", 0
	}
	j := closing(s[boldMarkerLen:])
	// Padding inside the markers means it is not emphasis, as in "2 ** 3 ** 4".
	if j <= 0 || isBlank(s[boldMarkerLen]) || isBlank(s[boldMarkerLen+j-1]) {
		return "", 0
	}
	return inline(s[boldMarkerLen:boldMarkerLen+j], emphasis{bold: true, faint: e.faint}), j + 2*boldMarkerLen
}

// closing finds the closing bold marker in s outside code spans and escapes, or -1.
func closing(s string) int {
	for i := 0; i < len(s); {
		switch {
		case s[i] == escapeMarker:
			i += escapeLen
		case s[i] == codeMarker:
			if j := strings.IndexByte(s[i+codeMarkerLen:], codeMarker); j > 0 {
				i += j + codeDelimiters
				continue
			}
			i++
		case strings.HasPrefix(s[i:], boldStars):
			return i
		default:
			i++
		}
	}
	return -1
}
