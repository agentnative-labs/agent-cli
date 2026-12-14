package tui

import "testing"

func TestDoubleUnderscoreIsNeverBold(t *testing.T) {
	for _, in := range []string{
		"__init__.py",
		"__bold__",
		"say __bold__ now",
		"(__bold__)",
		"foo__bar__baz",
		"x__a__",
	} {
		got, _, _ := renderMarkdown(in, 0)
		if got != in {
			t.Errorf("%q: got %q, want it unchanged", in, got)
		}
	}
	if got, _, _ := renderMarkdown("foo**bar**baz", 0); plain(got) != "foobarbaz" {
		t.Errorf("stars inside a word: got %q", plain(got))
	}
}

func TestLongFenceNeedsAnEqualOrLongerClose(t *testing.T) {
	s := newScript(t)
	s.say("intro\n````md\n```go\ncode **x**\n```\n````\nafter **b**")
	wantLines(t, s.out(), "● intro", "  ```go", "  code **x**", "  ```", "  after b")
}

func TestFenceCloseAllowsOnlySpaces(t *testing.T) {
	fence := 0
	for _, step := range []struct {
		in   string
		next int
		show bool
	}{
		{"  ````", 4, false},
		{"```` x", 4, true},
		{"`````` ", 0, false},
	} {
		_, next, show := renderMarkdown(step.in, fence)
		if next != step.next || show != step.show {
			t.Fatalf("%q in fence %d: next %d show %v", step.in, fence, next, show)
		}
		fence = next
	}
	if _, next, show := renderMarkdown("```go `x`", 0); next != 0 || !show {
		t.Fatalf("backtick in the info string opened a block: next %d show %v", next, show)
	}
}
