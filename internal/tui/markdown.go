package tui

import "strings"

const (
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
	n, rest := fenceRun(line)
	switch {
	case fence > 0 && n >= fence && strings.Trim(rest, " ") == "":
		return "", 0, false
	case fence == 0 && n >= minFenceLen && !strings.ContainsRune(rest, codeMarker):
		return "", n, false
	case fence > 0:
		return styleCode.Render(line), fence, true
	case isHeading(line):
		return inline(strings.TrimPrefix(strings.TrimLeft(line, headingMarker), headingSep), true), 0, true
	}
	return inline(line, false), 0, true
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
func inline(s string, bold bool) string {
	var out, plain strings.Builder
	flush := func() {
		if plain.Len() == 0 {
			return
		}
		if bold {
			out.WriteString(styleBold.Render(plain.String()))
		} else {
			out.WriteString(plain.String())
		}
		plain.Reset()
	}
	for i := 0; i < len(s); {
		if styled, n := span(s[i:]); n > 0 {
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
func span(s string) (string, int) {
	if s[0] == codeMarker {
		if j := strings.IndexByte(s[codeMarkerLen:], codeMarker); j > 0 {
			return styleCode.Render(s[codeMarkerLen : codeMarkerLen+j]), j + codeDelimiters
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
	return inline(s[boldMarkerLen:boldMarkerLen+j], true), j + 2*boldMarkerLen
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
