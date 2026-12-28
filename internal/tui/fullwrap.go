package tui

import (
	"io"
	"strings"
	"unicode/utf8"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// splitWide cuts a line into pieces that fit the width both by grapheme and per code point: the
// viewport wraps by the first measure and Bubble Tea clips by the second, so a piece that is too
// wide under either would be wrapped again or lose its last cells.
func splitWide(line string, width int) []string {
	// No character has more cells than bytes, so most lines need no walk.
	if len(line) <= width {
		return []string{line}
	}
	width = max(width, 1)
	var cut strings.Builder
	start, used := 0, 0
	put := func(at, cells int) {
		// An empty piece takes anything, so a rune wider than the width cannot stall the loop.
		if used > 0 && used+cells > width {
			cut.WriteString(line[start:at])
			cut.WriteByte('\n')
			start, used = at, 0
		}
		used += cells
	}
	for at := 0; at < len(line); {
		seq, cells := nextCluster(line[at:])
		if cells <= width {
			put(at, cells)
		} else {
			// A joined sequence wider than the view is drawn as its runes anyway.
			for i, r := range seq {
				put(at+i, ansi.StringWidthWc(string(r)))
			}
		}
		at += len(seq)
	}
	if start == 0 {
		return []string{line}
	}
	cut.WriteString(line[start:])
	return dropBlankTail(restyle(cut.String()))
}

// nextCluster is the first grapheme cluster or escape sequence of s and the larger of its two widths.
func nextCluster(s string) (string, int) {
	seq, cells, n, _ := ansi.DecodeSequence(s, ansi.NormalState, nil)
	// The decoder returns an ASCII character without the marks after it, which can widen it (keycaps).
	if cells > 0 && n == 1 && len(s) > n && s[n] >= utf8.RuneSelf {
		seq, cells = ansi.FirstGraphemeCluster(s, ansi.GraphemeWidth)
	}
	return seq, max(cells, ansi.StringWidthWc(seq))
}

// restyle splits s at its newlines, closing the styles before each break and reopening them after it.
func restyle(s string) []string {
	var styled strings.Builder
	w := lipgloss.NewWrapWriter(&styled)
	_, _ = io.WriteString(w, s)
	_ = w.Close()
	return strings.Split(styled.String(), "\n")
}

// dropBlankTail removes the blank pieces after the first: they are padding pushed over the edge and
// would show as an empty coloured row.
func dropBlankTail(pieces []string) []string {
	kept := pieces[:1]
	for _, p := range pieces[1:] {
		if strings.TrimSpace(ansi.Strip(p)) != "" {
			kept = append(kept, p)
		}
	}
	return kept
}

func splitLines(lines []string, width int) []string {
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		out = append(out, splitWide(line, width)...)
	}
	return out
}
