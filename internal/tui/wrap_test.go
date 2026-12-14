package tui

import (
	"slices"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
)

const (
	wrapWidth = 20
	longText  = "aaaa bbbb cccc dddd eeee ffff gggg hhhh iiii"
)

func TestBlankLineRunsCommitOnce(t *testing.T) {
	s := newScript(t)
	s.say("a\n\n\nb\n \n\t\n\nc")
	wantLines(t, s.out(), "● a", "", "  b", "", "  c")
}

func TestBlankLinesInsideFenceAreExact(t *testing.T) {
	s := newScript(t)
	s.say("a\n```\nx\n\n\ny\n```\n\n\nb")
	got := s.out()
	want := []string{"● a", "  x", "", "", "  y", "", "  b"}
	if !slices.Equal(got, want) {
		t.Fatalf("lines %q\nwant  %q", got, want)
	}
}

func TestTailAndCommittedWrapMatch(t *testing.T) {
	s := newScript(t)
	s.r.width = wrapWidth
	s.say(longText)
	tail := strings.Split(plain(s.r.TailView(wrapWidth)), "\n")
	if len(tail) < 2 {
		t.Fatalf("text did not wrap: %q", tail)
	}
	s.say("\n")
	if got := plainAll(s.lines); !slices.Equal(got, tail) {
		t.Fatalf("committed %q\ntail      %q", got, tail)
	}
	for _, row := range tail[1:] {
		if !strings.HasPrefix(row, replyIndent) {
			t.Fatalf("row %q lost the indent", row)
		}
	}
}

func TestFencedLinesAreNotWrapped(t *testing.T) {
	s := newScript(t)
	s.r.width = wrapWidth
	s.say("```\n" + longText + "\n```\n")
	if got := plainAll(s.lines); !slices.Equal(got, []string{"● " + longText}) {
		t.Fatalf("lines %q", got)
	}
}

func TestUnknownWidthDoesNotWrap(t *testing.T) {
	s := newScript(t)
	s.say(longText + "\n")
	if got := plainAll(s.lines); !slices.Equal(got, []string{"● " + longText}) {
		t.Fatalf("lines %q", got)
	}
}

func TestTailIsCappedToItsLastRows(t *testing.T) {
	s := newScript(t)
	s.say(strings.Repeat("word ", 400) + "end")
	rows := strings.Split(plain(s.r.TailView(wrapWidth)), "\n")
	if len(rows) != tailMaxRows || !strings.HasSuffix(rows[len(rows)-1], "end") {
		t.Fatalf("tail rows %q", rows)
	}
}

func TestWrapUsesDisplayWidth(t *testing.T) {
	const wide = "日本語日本語日本語日本語"
	s := newScript(t)
	s.r.width = 12
	s.say(wide + "\n")
	got := plainAll(s.lines)
	if len(got) < 2 {
		t.Fatalf("text did not wrap: %q", got)
	}
	var joined strings.Builder
	for _, row := range got {
		if w := lipgloss.Width(row); w > 12 {
			t.Fatalf("row %q is %d columns wide", row, w)
		}
		joined.WriteString(string([]rune(row)[lipgloss.Width(replyIndent):]))
	}
	if joined.String() != wide {
		t.Fatalf("wrapped text %q", joined.String())
	}
}
