package tui

import (
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
)

func plain(s string) string { return ansiPattern.ReplaceAllString(s, "") }

func plainAll(lines []string) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = plain(l)
	}
	return out
}

// plainUserRows is plainAll for lines that include user block rows, whose padding is trimmed.
func plainUserRows(lines []string) []string {
	out := plainAll(lines)
	for i, l := range out {
		out[i] = strings.TrimRight(l, " ")
	}
	return out
}

func TestMarkdownInlineText(t *testing.T) {
	for in, want := range map[string]string{
		"a **b** c":               "a b c",
		"use `fmt.Println` now":   "use fmt.Println now",
		"**bold `code` more**":    "bold code more",
		"`a**b**c` and **d**":     "a**b**c and d",
		"`**x**`":                 "**x**",
		"# Title":                 "Title",
		"### Third **bold** more": "Third bold more",
		"###### Sixth":            "Sixth",
		"####### seven":           "####### seven",
		"#nospace":                "#nospace",
		"#":                       "#",
		"**unbalanced":            "**unbalanced",
		"one ` tick":              "one ` tick",
		"2 ** 3 ** 4":             "2 ** 3 ** 4",
		`\*\*x\*\*`:               `\*\*x\*\*`,
		"\\`x\\`":                 "\\`x\\`",
		"****":                    "****",
		"**":                      "**",
		"``":                      "``",
		"- item **b**":            "- item b",
		"  1. keep `c`":           "  1. keep c",
		"İstanbul **çok güzel** şehir ve `kod`": "İstanbul çok güzel şehir ve kod",
		"a * b _ c": "a * b _ c",
	} {
		got, fence, show := renderMarkdown(in, 0)
		if plain(got) != want || fence != 0 || !show {
			t.Errorf("%q: got %q fence %v show %v, want %q", in, plain(got), fence, show, want)
		}
	}
}

func TestMarkdownStylesAndWidth(t *testing.T) {
	cases := map[string]string{
		"a **b** c":     "a " + styleBold.Render("b") + " c",
		"x `c` y":       "x " + styleCode.Render("c") + " y",
		"## T":          styleBold.Render("T"),
		"# T `c`":       styleBold.Render("T ") + styleCode.Render("c"),
		"**a `c` b**":   styleBold.Render("a ") + styleCode.Render("c") + styleBold.Render(" b"),
		"plain":         "plain",
		"`a**b`":        styleCode.Render("a**b"),
		"tab\t**b**\tx": "tab\t" + styleBold.Render("b") + "\tx",
	}
	for in, want := range cases {
		if got, _, _ := renderMarkdown(in, 0); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
	got, _, _ := renderMarkdown("İstanbul **çok güzel** şehir", 0)
	if w := lipgloss.Width(got); w != lipgloss.Width("İstanbul çok güzel şehir") {
		t.Errorf("width %d", w)
	}
}

func TestMarkdownFence(t *testing.T) {
	var fence int
	step := func(in string) (string, bool) {
		out, next, show := renderMarkdown(in, fence)
		fence = next
		return out, show
	}
	if _, show := step("```go"); show || fence != minFenceLen {
		t.Fatalf("opening fence shown or not tracked")
	}
	for _, in := range []string{"  **x** `y` # z", "\tindented", "```inner `tick`"} {
		out, show := step(in)
		if !show || out != styleCode.Render(in) {
			t.Fatalf("inner line %q rendered %q show %v", in, out, show)
		}
	}
	if _, show := step("```"); show || fence != 0 {
		t.Fatal("closing fence shown or not tracked")
	}
	if out, _ := step("after **b**"); !strings.Contains(out, styleBold.Render("b")) {
		t.Fatalf("markdown off after the fence: %q", out)
	}
}

func TestMarkdownFenceLikeTextIsKept(t *testing.T) {
	got, fence, show := renderMarkdown("```inline``` text", 0)
	if fence != 0 || !show || plain(got) != "``inline`` text" {
		t.Fatalf("got %q fence %v show %v", got, fence, show)
	}
}
