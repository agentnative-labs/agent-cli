package tool

import (
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
)

func TestLabel(t *testing.T) {
	for _, tc := range []struct{ name, description, prompt, want string }{
		{"description wins", "map the auth flow", "Please read every file under internal/auth", "map the auth flow"},
		{"no description uses the first prompt line", "", "Repository to inspect\nsecond line", "Repository to inspect"},
		{"blank description falls back", " \t ", "scan it", "scan it"},
		{"multi-line description keeps its first line", "first line\nsecond line", "prompt", "first line"},
		{"leading blank lines are skipped", "", "\n\n  real start\nmore", "real start"},
		{"control characters are dropped", "map\x1b[31m the\x00 flow\r", "p", "map[31m the flow"},
		{"tab becomes a space", "map\tthe flow", "p", "map the flow"},
		{"nothing to show", "", "\n \x01\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Label(tc.description, tc.prompt); got != tc.want {
				t.Fatalf("Label(%q, %q) = %q, want %q", tc.description, tc.prompt, got, tc.want)
			}
		})
	}
}

func TestLabelTruncatesToDisplayCells(t *testing.T) {
	for name, in := range map[string]string{
		"ascii":      strings.Repeat("abcdefghij", 6),
		"wide runes": strings.Repeat("界", 30),
	} {
		got := Label(in, "")
		if w := lipgloss.Width(got); w > LabelMaxWidth || !strings.HasSuffix(got, labelEllipsis) {
			t.Errorf("%s: %q is %d cells", name, got, w)
		}
	}
	if got := Label(strings.Repeat("x", LabelMaxWidth), ""); got != strings.Repeat("x", LabelMaxWidth) {
		t.Errorf("a label of exactly the limit was cut: %q", got)
	}
}
