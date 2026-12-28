package tui

import (
	"slices"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/llm"
)

// smallTable is deliberately unaligned, so raw and aligned output differ on every row.
const smallTable = "| name | n |\n|---|---|\n| a | 100 |"

var (
	smallTableRaw     = strings.Split(smallTable, "\n")
	smallTableAligned = []string{"| name | n   |", "|------|-----|", "| a    | 100 |"}
)

func TestTableAligned(t *testing.T) {
	s := newScript(t)
	s.say("| # | Paket | Dosya |\n|:--|:-:|--:|\n| 72, 24 | **çığ** ölçüsü | `a|b` |\n| 1 | 漢字 | x |\n")
	wantLines(t, s.out(),
		"● | #      | Paket      | Dosya |",
		"  |--------|------------|-------|",
		"  | 72, 24 | çığ ölçüsü | a|b   |",
		"  | 1      | 漢字       | x     |")
}

func TestTableStyles(t *testing.T) {
	lines, ok := renderTable([]string{"| h |", "|---|", "| **b** |"})
	pipe := dim.Render(tablePipe)
	want := []string{
		pipe + " " + styleBold.Render("h") + " " + pipe,
		dim.Render("|---|"),
		pipe + " " + styleBold.Render("b") + " " + pipe,
	}
	if !ok || !slices.Equal(lines, want) {
		t.Fatalf("ok %v lines %q", ok, lines)
	}
}

func TestTableCells(t *testing.T) {
	for name, tc := range map[string]struct{ in, want []string }{
		"escaped pipe":          {[]string{`| a\|b | c |`, "|-|-|"}, []string{`| a\|b | c |`, "|------|---|"}},
		"short and long rows":   {[]string{"| a | b |", "|-|-|", "| 1 |", "| 1 | 2 | 3 |"}, []string{"| a | b |   |", "|---|---|---|", "| 1 |   |   |", "| 1 | 2 | 3 |"}},
		"no trailing pipe":      {[]string{"  | a | b", "|---|---", "| 1 | 2"}, []string{"| a | b |", "|---|---|", "| 1 | 2 |"}},
		"tab in a cell":         {[]string{"|a\tb|", "|-|"}, []string{"| a b |", "|-----|"}},
		"empty last cell stays": {[]string{"| a |  |", "|-|-|"}, []string{"| a |  |", "|---|--|"}},
	} {
		lines, ok := renderTable(tc.in)
		if got := plainAll(lines); !ok || !slices.Equal(got, tc.want) {
			t.Errorf("%s: ok %v lines %q, want %q", name, ok, got, tc.want)
		}
	}
}

func TestPipeRowsWithoutDelimiterStayRaw(t *testing.T) {
	for _, rows := range [][]string{
		{"| one |"},
		{"| a | b |", "| 1 | **2** |"},
		{"| a |", "| : |"},
		{"| a |", "|"},
		{"| a |", "| 1 |", "|---|"},
	} {
		s := newScript(t)
		want := make([]string, len(rows))
		for i, row := range rows {
			s.say(row + "\n")
			text, _, _ := renderMarkdown(row, 0)
			want[i] = plain(replyIndent + text)
		}
		want[0] = plain(replyPrefix) + strings.TrimPrefix(want[0], replyIndent)
		if got := s.out(); !slices.Equal(got, want) {
			t.Errorf("%q: lines %q, want %q", rows, got, want)
		}
	}
}

func TestTableEmojiSelector(t *testing.T) {
	const selector = "\uFE0F"
	rows := []string{"| state |", "|---|", "| \u26A0\uFE0F test |", "| \u2705 ok |", "| plain text |"}

	s := newScript(t)
	s.say(strings.Join(rows, "\n"))
	got := s.out()
	if len(got) != len(rows) {
		t.Fatalf("lines %q", got)
	}
	for _, line := range got {
		if strings.Contains(line, selector) {
			t.Errorf("selector kept in %q", line)
		}
		if g, w := lipgloss.Width(line), lipgloss.Width(got[0]); g != w {
			t.Errorf("grapheme width %d of %q, want %d", g, line, w)
		}
		if g, w := ansi.StringWidthWc(line), ansi.StringWidthWc(got[0]); g != w {
			t.Errorf("wcwidth %d of %q, want %d", g, line, w)
		}
	}

	s = newScript(t)
	s.say(rows[2] + "\n" + rows[3] + "\n")
	if raw := strings.Join(s.out(), "\n"); !strings.Contains(raw, selector) {
		t.Fatalf("selector dropped outside a table: %q", raw)
	}
}

func TestTableEmojiJoinedSequence(t *testing.T) {
	const joined = "\u2764\uFE0F\u200D\U0001F525"
	lines, ok := renderTable([]string{"| a | b |", "|-|-|", "| " + joined + " | \u26A0\uFE0F |"})
	if !ok {
		t.Fatal("not a table")
	}
	row := plain(lines[2])
	if !strings.Contains(row, joined) || strings.Contains(row, "\u26A0\uFE0F") || !strings.Contains(row, "\u26A0") {
		t.Fatalf("row %q", row)
	}
}

func TestTableRowsEqualPerCodePoint(t *testing.T) {
	lines, ok := renderTable([]string{
		"| cell | note |",
		"|---|---|",
		"| \u2705 \U0001F680 \U0001F468\u200D\U0001F469\u200D\U0001F467 | emoji |",
		"| 日本語 한국어 | CJK |",
		"| e\u0301 | combining |",
		"| İstanbul çığ şöför | |",
	})
	if !ok {
		t.Fatal("not a table")
	}
	got := plainAll(lines)
	for _, line := range got {
		if g, w := ansi.StringWidthWc(line), ansi.StringWidthWc(got[0]); g != w {
			t.Errorf("width %d of %q, want %d", g, line, w)
		}
	}
}

func TestTableEmojiWidthBoundary(t *testing.T) {
	const family = "\U0001F468\u200D\U0001F469\u200D\U0001F467"
	// The family row is the widest, so the boundary depends on how the sequence is measured.
	rows := []string{"|state|", "|---|", "|\u26A0\uFE0F warning|", "|" + family + " warning|"}
	aligned := []string{
		"| state          |", "|----------------|", "| \u26A0 warning      |", "| " + family + " warning |",
	}
	exact := ansi.StringWidthWc(replyPrefix + aligned[0])

	s := newScript(t)
	s.r.width = exact
	s.say(strings.Join(rows, "\n"))
	wantLines(t, s.out(), "● "+aligned[0], "  "+aligned[1], "  "+aligned[2], "  "+aligned[3])

	s = newScript(t)
	s.r.width = exact - 1
	s.say(strings.Join(rows, "\n"))
	wantLines(t, s.out(), "● "+rows[0], "  "+rows[1], "  "+rows[2], "  "+rows[3])
}

func TestTableEmojiHeaderBoundary(t *testing.T) {
	const family = "\U0001F468\u200D\U0001F469\u200D\U0001F467"
	// The fit check reads the header, so only an emoji there tells the two measures apart.
	rows := []string{"|" + family + "|", "|---|", "|a|"}
	aligned := []string{"| " + family + " |", "|--------|", "| a      |"}
	exact := ansi.StringWidthWc(replyPrefix + aligned[0])

	s := newScript(t)
	s.r.width = exact
	s.say(strings.Join(rows, "\n"))
	wantLines(t, s.out(), "● "+aligned[0], "  "+aligned[1], "  "+aligned[2])

	s = newScript(t)
	s.r.width = exact - 1
	s.say(strings.Join(rows, "\n"))
	wantLines(t, s.out(), "● "+rows[0], "  "+rows[1], "  "+rows[2])
}

func TestTableSpacing(t *testing.T) {
	s := newScript(t)
	s.say("before\n\n\n" + smallTable + "\n\n\nafter\n" + smallTable + "\nlast")
	wantLines(t, s.out(),
		"● before", "",
		"  | name | n   |", "  |------|-----|", "  | a    | 100 |", "",
		"  after",
		"  | name | n   |", "  |------|-----|", "  | a    | 100 |",
		"  last")
}

func TestTableAfterToolAndBeforeTool(t *testing.T) {
	s := newScript(t)
	s.tool("one", false)
	s.say(smallTable)
	s.tool("two", false)
	wantLines(t, s.out(),
		"bash      one  1.0s", "",
		"● | name | n   |", "  |------|-----|", "  | a    | 100 |", "",
		"bash      two  1.0s")
}

func TestTableTooWideStaysRaw(t *testing.T) {
	exact := lipgloss.Width(replyPrefix + smallTableAligned[0])
	s := newScript(t)
	s.r.width = exact
	s.say(smallTable)
	wantLines(t, s.out(), "● | name | n   |", "  |------|-----|", "  | a    | 100 |")

	s = newScript(t)
	s.r.width = exact - 1
	s.say(smallTable)
	wantLines(t, s.out(), "● "+smallTableRaw[0], "  "+smallTableRaw[1], "  "+smallTableRaw[2])
}

func TestTableInFenceUntouched(t *testing.T) {
	s := newScript(t)
	s.say("```\n" + smallTable + "\n```\n")
	wantLines(t, s.out(), "● "+smallTableRaw[0], "  "+smallTableRaw[1], "  "+smallTableRaw[2])
}

func TestTableTailCounter(t *testing.T) {
	s := newScript(t)
	s.say("| a | b |\n")
	if got := plain(s.r.TailView(80)); got != "  table: 1 rows" {
		t.Fatalf("tail %q", got)
	}
	s.say("|---|---|\n| 1")
	if got := plain(s.r.TailView(80)); got != "  table: 2 rows\n● | 1" {
		t.Fatalf("tail %q", got)
	}
	if len(s.lines) != 0 {
		t.Fatalf("held rows committed: %q", s.lines)
	}
}

func TestInterruptedWithOnlyHeldRows(t *testing.T) {
	s := newScript(t)
	s.say("| a |\n")
	s.emit(runP, agent.EventInterrupted)
	wantLines(t, plainAll(s.lines), "● | a |", replyIndent+interruptedMark)
}

func TestSubagentTable(t *testing.T) {
	s := newScript(t)
	s.emit(runP, agent.EventRunStarted)
	s.emit(runA, agent.EventRunStarted)
	finish := func() {
		s.emit(runA, agent.EventToolStarted, call("a1", "bash", "x"))
		s.emit(runA, agent.EventToolFinished, call("a1", "bash", "x"))
	}
	finish()
	s.emit(runA, agent.EventTextDelta, text(smallTable+"\n"))
	// The same call again must not be counted into the line above the held table.
	finish()
	got := plainAll(s.detail(runA, 20))
	if len(got) != 7 || !slices.Equal(got[2:5], smallTableAligned) || got[1] != "" || got[5] != "" || got[0] != got[6] {
		t.Fatalf("before a tool line: %q", got)
	}
	s.emit(runA, agent.EventTextDelta, text(smallTable))
	s.emit(runA, agent.EventWaiting)
	got = plainAll(s.detail(runA, 20))
	if !slices.Equal(got[len(got)-3:], smallTableAligned) {
		t.Fatalf("at the end of a message: %q", got)
	}
}

func TestReplayTable(t *testing.T) {
	_, got := resumedHarness(t, Options{}, []llm.Message{assistantMsg("x\n\n" + smallTable)})
	want := []string{"● x", "", "  | name | n   |", "  |------|-----|", "  | a    | 100 |"}
	if len(got) < len(want) || !slices.Equal(got[:len(want)], want) {
		t.Fatalf("replay %q", got)
	}
}
