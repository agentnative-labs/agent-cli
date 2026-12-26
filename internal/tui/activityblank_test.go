package tui

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/colorprofile"

	"github.com/agentnative-labs/agent-cli/internal/agent"
)

const (
	editA = "  edit      a.go"
	readA = "  read      a"
)

func TestActivityLogBlankRules(t *testing.T) {
	delta := func(s string) func(*script) {
		return func(s2 *script) { s2.emit(runA, agent.EventTextDelta, text(s)) }
	}
	tool := func(name, summary string) func(*script) {
		return func(s *script) { s.subTool(name, summary, 0, false) }
	}
	tests := []struct {
		name string
		do   []func(*script)
		want []string
	}{
		{"whitespace only text between identical tools", []func(*script){tool("edit", "a.go"), delta("  \n"), tool("edit", "a.go")},
			[]string{editA + "  ×2"}},
		{"whitespace only text between different tools", []func(*script){tool("edit", "a.go"), delta("  \n"), tool("read", "a")},
			[]string{editA, readA}},
		{"trailing blanks then tool", []func(*script){delta("one\n\n\n"), tool("read", "a")},
			[]string{"one", "", readA}},
		{"whitespace blanks collapse between text", []func(*script){delta("one\n \n\t\n\ntwo\n")},
			[]string{"one", "", "two"}},
		{"blank deltas keep grouping", []func(*script){tool("edit", "a.go"), delta("\n"), tool("edit", "a.go")},
			[]string{editA + "  ×2"}},
		{"partial line between identical tools", []func(*script){tool("edit", "a.go"), delta("hi"), tool("edit", "a.go")},
			[]string{editA, "", "hi", "", editA}},
		{"partial blank between identical tools", []func(*script){tool("edit", "a.go"), delta("  "), tool("edit", "a.go")},
			[]string{editA + "  ×2"}},
		{"blank first line of a code block after tools", []func(*script){tool("read", "a"), delta("```\n\ncode\n```\n")},
			[]string{readA, "", "", "code"}},
		{"blank lines inside a code block are kept", []func(*script){delta("```\na\n\n\nb\n```\n")},
			[]string{"a", "", "", "b"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := newScript(t)
			for _, do := range tc.do {
				do(s)
			}
			s.emit(runA, agent.EventWaiting)
			wantLog(t, s, tc.want...)
		})
	}
}

// The code style renders an empty line as a bare colour sequence pair, so the stored row is not
// "" with colour; the downgrade to no colour leaves it empty. Either way the row must stay.
func TestActivityLogCodeBlankLineSurvivesColourModes(t *testing.T) {
	var l activityLog
	l.addTool(toolEntry{name: "read", summary: "a", count: 1})
	l.addText("```\n\ncode\n```\n")
	if len(l.lines) != 4 {
		t.Fatalf("lines %q", l.lines)
	}
	for _, p := range []colorprofile.Profile{colorprofile.TrueColor, colorprofile.ASCII} {
		var out bytes.Buffer
		w := &colorprofile.Writer{Forward: &out, Profile: p}
		if _, err := w.Write([]byte(strings.Join(l.lines, "\n"))); err != nil {
			t.Fatal(err)
		}
		rows := strings.Split(out.String(), "\n")
		if len(rows) != 4 || plain(rows[1]) != "" || plain(rows[2]) != "" || plain(rows[3]) != "code" {
			t.Fatalf("profile %v: rows %q", p, rows)
		}
	}
}

func TestActivityLogCapDropsLeadingBlankLines(t *testing.T) {
	var l activityLog
	// A code block keeps its blank lines, so blanks can land on the edge of the cap.
	l.addText("```\n")
	for range 3 {
		l.addText("\n")
	}
	for i := range activityLogMax - 3 {
		l.addText(fmt.Sprintf("line %d\n", i))
	}
	if len(l.lines) != activityLogMax || plain(l.lines[0]) != "" {
		t.Fatalf("setup: %d lines, first %q", len(l.lines), l.lines[0])
	}
	l.addText("more\n")
	if strings.TrimSpace(plain(l.lines[0])) == "" || l.dropped != 3 || len(l.lines) != activityLogMax-2 {
		t.Fatalf("first %q, dropped %d, lines %d", l.lines[0], l.dropped, len(l.lines))
	}
}

func TestToolLineShorteningEdges(t *testing.T) {
	tests := []struct {
		dirs          displayDirs
		name, summary string
		want          string
	}{
		{testDirs(), "bash", "cd /w/proj/sub && x", "cd /w/proj/sub && x"},
		{testDirs(), "bash", "cd /w/proj && ", "cd /w/proj && "},
		{testDirs(), "bash", "cd /w/proj &&", "cd /w/proj &&"},
		{testDirs(), "read", "/w/proj/", "."},
		{displayDirs{cwd: "/", home: testHome}, "read", "/etc/hosts", "etc/hosts"},
		{displayDirs{cwd: "/", home: testHome}, "read", "/", "."},
		{displayDirs{cwd: "/", home: testHome}, "bash", "cd / && ls", "ls"},
		{displayDirs{cwd: "/home/u/p", home: "/home/u"}, "read", "/home/u/p/a.go", "a.go"},
		{displayDirs{cwd: "/home/u/p", home: "/home/u"}, "read", "/home/u/q/a.go", "~/q/a.go"},
		{displayDirs{cwd: "/home/u", home: "/home/u"}, "read", "/home/u/a.go", "a.go"},
		{displayDirs{cwd: "/home/u", home: "/home/u"}, "read", "/home/u", "."},
	}
	for _, tc := range tests {
		got := plain(tc.dirs.newToolEntry(tc.name, tc.summary, 0, false).render())
		if want := fmt.Sprintf("%-*s  %s", toolNameColumn, tc.name, tc.want); got != want {
			t.Errorf("%+v %s %q: got %q, want %q", tc.dirs, tc.name, tc.summary, got, want)
		}
	}
}

func TestActivityLogBlankKeepsOrderAndCounts(t *testing.T) {
	s := newScript(t)
	s.subTool("edit", "a.go", time.Second, false)
	s.emit(runA, agent.EventTextDelta, text("\n"))
	s.subTool("edit", "a.go", time.Second, false)
	if got := s.logLines(); !slices.Equal(got, []string{editA + "  2.0s  ×2"}) {
		t.Fatalf("log %q", got)
	}
}
