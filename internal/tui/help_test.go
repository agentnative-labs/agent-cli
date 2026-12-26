package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/agentnative-labs/agent-cli/internal/llmtest"
)

func TestHelpPrintsBlock(t *testing.T) {
	h := newHarness(t)
	h.submit(commandHelp)
	text := strings.Join(h.printed, "\n")
	for _, want := range []string{keyEnter, keyShiftEnter, keyCtrlJ, keyEsc, keyCtrlC, keyCtrlD, commandHelp, commandClear, commandQuit, helpSend, helpNote, keyEnter + helpEmpty, helpSendNow} {
		if !strings.Contains(text, want) {
			t.Errorf("help lacks %q:\n%s", want, text)
		}
	}
	for _, want := range []string{helpList, keyDown, keyUp + helpKeysSep + keyDown, helpEnterLst, helpSelect, helpOpen, helpBack} {
		if !strings.Contains(text, want) {
			t.Errorf("help lacks agent list entry %q", want)
		}
	}
	if !strings.Contains(helpNote, keyShiftEnter) || !strings.Contains(helpNote, keyCtrlJ) {
		t.Fatalf("note %q", helpNote)
	}
	if h.m.input.Value() != "" || h.m.running || len(h.srv.Requests()) != 0 {
		t.Fatalf("help: input %q running %v, %d requests", h.m.input.Value(), h.m.running, len(h.srv.Requests()))
	}
	if h.printed[len(h.printed)-1] != dim.Render(helpNote) {
		t.Fatalf("help not dim: %q", h.printed)
	}
}

func TestHelpDescriptionsAlign(t *testing.T) {
	widest := 0
	for _, e := range helpBlock {
		if e.text != "" {
			widest = max(widest, lipgloss.Width(e.name))
		}
	}
	want := lipgloss.Width(indent) + widest + lipgloss.Width(columnGap)

	lines := helpLines()
	if len(lines) != len(helpBlock)+1 {
		t.Fatalf("%d lines for %d rows", len(lines), len(helpBlock))
	}
	for i, e := range helpBlock {
		line := ansiPattern.ReplaceAllString(lines[i], "")
		if line != strings.TrimRight(line, " \t") {
			t.Errorf("trailing whitespace: %q", line)
		}
		if e.text == "" {
			continue
		}
		if !strings.HasSuffix(line, e.text) {
			t.Fatalf("row %q does not end with its description", line)
		}
		if col := lipgloss.Width(strings.TrimSuffix(line, e.text)); col != want {
			t.Errorf("description of %q starts at column %d, want %d", e.name, col, want)
		}
	}
}

func TestHelpWhileRunning(t *testing.T) {
	h := newHarness(t, slowCall("c1"), llmtest.TextReply("after"))
	h.submit("first")
	h.waitSlowTool()
	turn := h.m.turn

	h.submit(commandHelp)
	if !strings.Contains(strings.Join(h.printed, "\n"), commandClear) {
		t.Fatalf("no help printed: %q", h.printed)
	}
	if h.m.input.Value() != "" || !h.m.running || h.m.turn != turn || len(h.srv.Requests()) != 1 {
		t.Fatalf("running turn disturbed: input %q running %v turn %d, %d requests", h.m.input.Value(), h.m.running, h.m.turn, len(h.srv.Requests()))
	}
	h.send(keyEscMsg)
	h.until("cancelled turn", h.idle)
}

func TestShiftEnterInsertsNewline(t *testing.T) {
	h := newHarness(t)
	if got := keyShiftEnterMsg.String(); got != keyShiftEnter {
		t.Fatalf("key string %q", got)
	}
	h.send(tea.PasteMsg{Content: "a"})
	h.send(keyShiftEnterMsg)
	h.send(tea.PasteMsg{Content: "b"})
	if h.m.input.Value() != "a\nb" || h.m.running || len(h.srv.Requests()) != 0 {
		t.Fatalf("shift+enter: input %q running %v, %d requests", h.m.input.Value(), h.m.running, len(h.srv.Requests()))
	}
}

func TestCtrlJInsertsNewline(t *testing.T) {
	h := newHarness(t)
	h.send(tea.PasteMsg{Content: "a"})
	h.send(keyCtrlJMsg)
	h.send(tea.PasteMsg{Content: "b"})
	if h.m.input.Value() != "a\nb" || h.m.running {
		t.Fatalf("ctrl+j: input %q running %v", h.m.input.Value(), h.m.running)
	}
}

func TestHeaderEndsWithHelpHint(t *testing.T) {
	h := newHarnessWith(t, Options{Header: []string{"tester  fake/m  /p  session 0123abcd", "warning"}}, nil)
	if len(h.printed) != 2 || !strings.HasSuffix(h.printed[0], dim.Render(helpHint)) || h.printed[1] != "warning" {
		t.Fatalf("header %q", h.printed)
	}
	if !strings.HasSuffix(ansiPattern.ReplaceAllString(h.printed[0], ""), " · /help") {
		t.Fatalf("header text %q", h.printed[0])
	}
}
