package tool

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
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

func TestLabelDropsBidiControlsAndSeparators(t *testing.T) {
	var dropped []rune
	for r := rune(0x202a); r <= 0x202e; r++ {
		dropped = append(dropped, r)
	}
	for r := rune(0x2066); r <= 0x2069; r++ {
		dropped = append(dropped, r)
	}
	dropped = append(dropped, 0x2028, 0x2029)
	for _, r := range dropped {
		if got := Label("a"+string(r)+"b", ""); got != "ab" {
			t.Errorf("U+%04X survived: %q", r, got)
		}
	}
	joined := "a" + string(rune(0x200d)) + "b" + string(rune(0x200c)) + "c"
	if got := Label(joined, ""); got != joined {
		t.Errorf("joiners were dropped: %q", got)
	}
}

func TestLabelTruncatesToDisplayCells(t *testing.T) {
	for name, in := range map[string]string{
		"ascii":               strings.Repeat("abcdefghij", 6),
		"wide runes":          strings.Repeat("界", 30),
		"cjk text":            strings.Repeat("日本語のテキスト", 8),
		"emoji with selector": strings.Repeat("❤️", 30),
		"flag at boundary":    strings.Repeat("a", 36) + strings.Repeat("\U0001f1e9\U0001f1ea", 3),
		"joined emoji":        strings.Repeat("\U0001f469"+string(rune(0x200d))+"\U0001f4bb", 30),
	} {
		got := Label(in, "")
		if w := ansi.StringWidth(got); w > LabelMaxWidth || !strings.HasSuffix(got, labelEllipsis) {
			t.Errorf("%s: %q is %d cells", name, got, w)
		}
	}
	if got := Label(strings.Repeat("x", LabelMaxWidth), ""); got != strings.Repeat("x", LabelMaxWidth) {
		t.Errorf("a label of exactly the limit was cut: %q", got)
	}
}
