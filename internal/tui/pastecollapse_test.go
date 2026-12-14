package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// numberedLines is n short lines, "l1\nl2..." without a trailing newline.
func numberedLines(n int) string {
	parts := make([]string, n)
	for i := range parts {
		parts[i] = fmt.Sprintf("l%d", i+1)
	}
	return strings.Join(parts, "\n")
}

func TestPasteThresholds(t *testing.T) {
	cases := []struct {
		name, paste string
		want        string // the input afterwards; "" means the paste itself
	}{
		{"five lines", numberedLines(5), ""},
		{"five lines with trailing newline", numberedLines(5) + "\n", ""},
		{"exactly 500 chars", strings.Repeat("a", 500), ""},
		{"six lines", numberedLines(6), "[Pasted text #1 +6 lines]"},
		{"six lines crlf", strings.ReplaceAll(numberedLines(6), "\n", "\r\n"), "[Pasted text #1 +6 lines]"},
		{"six lines with trailing newline", numberedLines(6) + "\n", "[Pasted text #1 +6 lines]"},
		{"501 chars", strings.Repeat("a", 501), "[Pasted text #1 501 chars]"},
		{"501 chars with trailing newline", strings.Repeat("a", 501) + "\n", "[Pasted text #1 501 chars]"},
		{"500 chars with trailing newline", strings.Repeat("a", 500) + "\n", ""},
		{"few lines, many chars", strings.Repeat("a", 300) + "\n" + strings.Repeat("b", 300), "[Pasted text #1 +2 lines]"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.paste(tc.paste)
			want := tc.want
			if want == "" {
				want = tc.paste
			}
			if got := h.m.input.Value(); got != want {
				t.Fatalf("input %q, want %q", got, want)
			}
		})
	}
}

func TestFiveLinesWithCRLFAreNotCollapsedAndKeepFiveRows(t *testing.T) {
	h := newHarness(t)
	h.paste(strings.ReplaceAll(numberedLines(5), "\n", "\r\n"))
	if got := h.m.input.Value(); got != numberedLines(5) || h.m.input.LineCount() != 5 {
		t.Fatalf("input %q, %d rows", got, h.m.input.LineCount())
	}
}

func TestPasteNumberingIsSeparateAndResets(t *testing.T) {
	h := newHarness(t)
	h.paste(numberedLines(6))
	h.paste(numberedLines(7))
	h.paste(strings.Repeat("a", 600))
	want := "[Pasted text #1 +6 lines][Pasted text #2 +7 lines][Pasted text #3 600 chars]"
	if got := h.m.input.Value(); got != want {
		t.Fatalf("input %q, want %q", got, want)
	}
	h.m.input.Reset()
	h.submit(commandClear)
	if len(h.m.attach.texts) != 0 || h.m.attach.textSeq != 0 {
		t.Fatalf("clear kept %d texts, seq %d", len(h.m.attach.texts), h.m.attach.textSeq)
	}
	h.paste(numberedLines(6))
	if got := h.m.input.Value(); got != "[Pasted text #1 +6 lines]" {
		t.Fatalf("numbering after clear: %q", got)
	}
}

func TestPasteInsertsAtCursor(t *testing.T) {
	h := newHarness(t)
	h.paste("ab")
	h.send(tea.KeyPressMsg{Code: tea.KeyLeft})
	h.paste(numberedLines(6))
	if got := h.m.input.Value(); got != "a[Pasted text #1 +6 lines]b" {
		t.Fatalf("input %q", got)
	}
}

func TestLongPathShapedPasteThatIsNotAnImageIsCollapsed(t *testing.T) {
	h := newHarness(t)
	long := "/" + strings.Repeat("a", 600)
	h.paste(long)
	if got := h.m.input.Value(); got != "[Pasted text #1 601 chars]" {
		t.Fatalf("input %q", got)
	}
	short := "/no/such/file.txt"
	h.m.input.Reset()
	h.paste(short)
	if got := h.m.input.Value(); got != short {
		t.Fatalf("short path-shaped paste: %q", got)
	}
}

func TestPasteWhileTurnRuns(t *testing.T) {
	h := newHarness(t, slowCall("c1"))
	h.submit("go")
	h.waitSlowTool()
	h.paste(numberedLines(6))
	if got := h.m.input.Value(); got != "[Pasted text #1 +6 lines]" || len(h.m.attach.texts) != 1 {
		t.Fatalf("input %q, %d texts", got, len(h.m.attach.texts))
	}
	h.send(keyCtrlCMsg)
	h.until("turn end", h.idle)
}
