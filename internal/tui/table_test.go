package tui

import (
	"slices"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"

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
