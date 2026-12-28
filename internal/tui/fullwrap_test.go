package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// family is one emoji of three, two cells wide when joined and six per code point.
const family = "\U0001F468\u200D\U0001F469\u200D\U0001F467"

const (
	// warning is one cell per code point and two by grapheme.
	warning = "\u26A0\uFE0F"
	// thumb is four cells per code point and two by grapheme.
	thumb = "\U0001F44D\U0001F3FD"
	// keycap starts with an ASCII character, one cell per code point and two by grapheme.
	keycap = "1\uFE0F\u20E3"
)

// checkFits fails for a piece that the viewport would wrap again or Bubble Tea would clip.
func checkFits(t *testing.T, pieces []string, width int) {
	t.Helper()
	for _, p := range pieces {
		if g, c := ansi.StringWidth(p), ansi.StringWidthWc(p); g > width || c > width {
			t.Errorf("width %d: piece %q has %d cells by grapheme, %d per code point", width, p, g, c)
		}
	}
}

func TestSplitWideLeavesLinesThatFit(t *testing.T) {
	for _, line := range []string{"", "abc", styleBold.Render("0123456789"), "12345678" + warning, "      " + thumb} {
		if got := splitWide(line, 10); len(got) != 1 || got[0] != line {
			t.Errorf("pieces %q, want %q alone", got, line)
		}
	}
}

func TestSplitWideCutsASCIIAtTheWidth(t *testing.T) {
	const width = 10
	line := strings.Repeat("abc ", 20) + "end"
	pieces := splitWide(line, width)
	for i, p := range pieces[:len(pieces)-1] {
		if len(p) != width {
			t.Errorf("piece %d %q has %d cells", i, p, len(p))
		}
	}
	if got := strings.Join(pieces, ""); got != line {
		t.Fatalf("joined %q", got)
	}
}

func TestSplitWideFitsBothMeasures(t *testing.T) {
	const width = 10
	tests := []struct {
		name, line string
		want       int
	}{
		{"narrow symbol at the cut", "12345678" + warning + "abcdefghij" + "end", 3},
		{"narrow symbol over the cut", "123456789" + warning + "abcdefgh" + "end", 3},
		{"keycap over the cut", "abcdefghi" + keycap + "abcdefgh" + "end", 3},
		{"equal totals", "1234567" + thumb + "abcdef" + warning + warning + "end", 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pieces := splitWide(tt.line, width)
			checkFits(t, pieces, width)
			if len(pieces) != tt.want || wrappedRows([]string{tt.line}, width) != tt.want {
				t.Errorf("pieces %q, want %d", pieces, tt.want)
			}
			if got := strings.Join(pieces, ""); got != tt.line {
				t.Errorf("joined %q", got)
			}
		})
	}
	if line := tests[3].line; ansi.StringWidth(line) != ansi.StringWidthWc(line) {
		t.Fatal("the totals must be equal under both measures")
	}
}

func TestSplitWideDropsPaddingPushedOverTheEdge(t *testing.T) {
	r := NewReducer(newFakeClock().Now)
	r.width = 40
	rows := r.userLines("fix " + family + " now\nplain")
	if ansi.StringWidth(rows[0]) != r.width || ansi.StringWidthWc(rows[0]) <= r.width {
		t.Fatalf("row %q must be padded to the width by grapheme only", rows[0])
	}
	pieces := splitLines(rows, r.width)
	checkFits(t, pieces, r.width)
	if len(pieces) != len(rows) || wrappedRows(rows, r.width) != len(rows) {
		t.Fatalf("pieces %q for %d rows", pieces, len(rows))
	}
	for i := range rows {
		if got, want := strings.TrimRight(ansi.Strip(pieces[i]), " "), strings.TrimRight(ansi.Strip(rows[i]), " "); got != want {
			t.Errorf("row %d %q, want %q", i, got, want)
		}
	}
}

func TestSplitWideCutsByCodePointWidth(t *testing.T) {
	line := "name " + family + " " + family + " end"
	width := ansi.StringWidth(line) + 2
	if ansi.StringWidthWc(line) <= width {
		t.Fatal("the line must not fit per code point")
	}
	for _, w := range []int{width, 7, 4} {
		pieces := splitWide(line, w)
		if len(pieces) < 2 {
			t.Fatalf("width %d: not split: %q", w, pieces)
		}
		for _, p := range pieces {
			if n := ansi.StringWidthWc(p); n > w {
				t.Errorf("width %d: piece %q has %d cells", w, p, n)
			}
		}
		if got := ansi.Strip(strings.Join(pieces, "")); got != line {
			t.Errorf("width %d: joined %q", w, got)
		}
		if rows := wrappedRows([]string{line}, w); rows != len(pieces) {
			t.Errorf("width %d: %d rows for %d pieces", w, rows, len(pieces))
		}
	}
}

func TestSplitWideKeepsStyle(t *testing.T) {
	const bold = "\x1b[1m"
	line := styleBold.Render(family + " tail")
	pieces := splitWide(line, 6)
	if len(pieces) != 2 || !strings.HasPrefix(pieces[1], bold) || !strings.HasSuffix(pieces[0], ansi.ResetStyle) {
		t.Fatalf("pieces %q", pieces)
	}
	if got, want := ansi.Strip(strings.Join(pieces, "")), ansi.Strip(line); got != want {
		t.Fatalf("joined %q, want %q", got, want)
	}
}

func TestSplitWideEndsWhenARuneIsWiderThanTheView(t *testing.T) {
	line := family + "x"
	for _, width := range []int{1, 0} {
		if got := ansi.Strip(strings.Join(splitWide(line, width), "")); got != line {
			t.Fatalf("width %d: joined %q", width, got)
		}
	}
}

func TestFullScreenShowsTheEndOfAJoinedEmojiRow(t *testing.T) {
	const last = "LASTCELL"
	rows := []string{"| who | note |", "|---|---|", "| " + family + " | " + last + " |"}
	aligned, ok := renderTable(rows)
	if !ok {
		t.Fatal("not a table")
	}
	width := ansi.StringWidthWc(aligned[2]) - 2
	h := openFull(t, width, 24)
	h.say(append(rows, "after")...)
	view := viewLines(h)
	if !strings.Contains(strings.Join(view, "\n"), last) {
		t.Fatalf("view %q", view)
	}
	// The view string holds text the terminal would clip, so each row has to fit as drawn.
	for _, line := range view[1 : len(view)-1] {
		if n := ansi.StringWidthWc(strings.TrimRight(line, " ")); n > width {
			t.Errorf("row %q has %d cells, view is %d wide", line, n, width)
		}
	}
}
