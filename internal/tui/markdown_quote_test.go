package tui

import (
	"strings"
	"testing"
)

var styleFaint = literal.Faint(true)

func TestMarkdownQuoteText(t *testing.T) {
	for in, want := range map[string]string{
		"> text":          "text",
		">text":           "text",
		"> **b** and `c`": "b and c",
		"> # Title":       "Title",
		">":               "",
		"> ":              "",
		"> > nested":      "nested",
		">> nested":       "nested",
		"   > text":       "text",
		"    > text":      "    > text",
		"> - item":        "- item",
		`\> text`:         `\> text`,
		"a > b":           "a > b",
	} {
		got, fence, show := renderMarkdown(in, 0)
		if plain(got) != want || fence != 0 || !show {
			t.Errorf("%q: got %q fence %v show %v, want %q", in, plain(got), fence, show, want)
		}
	}
}

func TestMarkdownQuoteIsFaint(t *testing.T) {
	cases := map[string]string{
		"> text":      styleFaint.Render("text"),
		"> a **b** c": styleFaint.Render("a ") + styleFaint.Bold(true).Render("b") + styleFaint.Render(" c"),
		"> x `c` y":   styleFaint.Render("x ") + styleCode.Faint(true).Render("c") + styleFaint.Render(" y"),
		"> # T":       styleFaint.Bold(true).Render("T"),
		"text":        "text",
	}
	for in, want := range cases {
		if got, _, _ := renderMarkdown(in, 0); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

func TestMarkdownQuoteMarkerInsideFenceIsKept(t *testing.T) {
	out, next, show := renderMarkdown("> code", minFenceLen)
	if !show || next != minFenceLen || out != styleCode.Render("> code") {
		t.Fatalf("got %q next %d show %v", out, next, show)
	}
}

func TestQuoteHasNoLazyContinuation(t *testing.T) {
	s := newScript(t)
	s.say("> quoted\nplain **b**\n")
	if got := s.out(); strings.Join(got, "|") != "● quoted|  plain b" {
		t.Fatalf("lines %q", got)
	}
	base := newScript(t)
	base.say("quoted\nplain **b**\n")
	base.out()
	if got, want := s.lines[len(s.lines)-1], base.lines[len(base.lines)-1]; got != want {
		t.Fatalf("line after a quote differs: %q, want %q", got, want)
	}
}

func TestMarkdownQuoteWhitespaceAndNesting(t *testing.T) {
	for in, want := range map[string]string{
		">  ":         "",
		">\t":         "",
		"> \t ":       "",
		">  > x":      "x",
		">   > x":     "x",
		">    > x":    "   > x",
		"> >  > x":    "x",
		">  text  ":   " text  ",
		"> > ":        "",
		">  >    > x": "   > x",
	} {
		got, fence, show := renderMarkdown(in, 0)
		if plain(got) != want || fence != 0 || !show {
			t.Errorf("%q: got %q fence %v show %v, want %q", in, plain(got), fence, show, want)
		}
	}
}

func TestMarkdownQuotedFenceLineDoesNotOpenAFence(t *testing.T) {
	_, fence, show := renderMarkdown("> ```", 0)
	if fence != 0 || !show {
		t.Fatalf("quoted fence opened a fence: %d show %v", fence, show)
	}
	got, fence, show := renderMarkdown("**b**", fence)
	if got != styleBold.Render("b") || fence != 0 || !show {
		t.Fatalf("next line %q fence %d show %v", got, fence, show)
	}
}

func TestMarkdownIndentedFenceIsNotAQuote(t *testing.T) {
	out, fence, show := renderMarkdown("  ```", 0)
	if out != "" || fence != minFenceLen || show {
		t.Fatalf("got %q fence %d show %v", out, fence, show)
	}
}
