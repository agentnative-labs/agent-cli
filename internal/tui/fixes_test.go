package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/semiherdogan/agent-cli/internal/agent"
)

const esc = "\x1b"

func TestScrollbackFollowsTheColourProfile(t *testing.T) {
	lines := []string{styleAccent.Render("a"), dim.Render("b") + styleError.Render(" (error)"), styleBold.Render("c")}
	want := plainAll(lines)

	off := newHarness(t)
	off.send(tea.ColorProfileMsg{Profile: colorprofile.NoTTY})
	before := len(off.printed)
	off.m.printLines(lines)
	got := off.printed[before:]
	if strings.Contains(strings.Join(got, "\n"), esc) {
		t.Fatalf("escape sequences without colour: %q", got)
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("text %q, want %q", got, want)
	}

	h := newHarness(t)
	h.send(tea.ColorProfileMsg{Profile: colorprofile.TrueColor})
	before = len(h.printed)
	h.m.printLines(lines)
	if got := h.printed[before:]; strings.Join(got, "\n") != strings.Join(lines, "\n") {
		t.Fatalf("full profile changed the styles: %q", got)
	}
}

func TestScrollbackDownsamplesReducedProfiles(t *testing.T) {
	h := newHarness(t)
	h.send(tea.ColorProfileMsg{Profile: colorprofile.ASCII})
	before := len(h.printed)
	h.m.printLines([]string{styleAccent.Render("a") + styleBold.Render("b")})
	got := strings.Join(h.printed[before:], "\n")
	if strings.Contains(got, "[94m") || strings.Contains(got, "[38;5;12m") || !strings.Contains(got, esc) {
		t.Fatalf("colour kept or bold lost under the ASCII profile: %q", got)
	}
}

func TestPasteInListReturnsToInput(t *testing.T) {
	h := runningHarness(t)
	h.send(keyDownMsg)
	if !h.m.focusList {
		t.Fatal("not in the list")
	}
	h.send(tea.PasteMsg{Content: "pasted"})
	if h.m.focusList || !h.m.input.Focused() || h.m.input.Value() != "pasted" {
		t.Fatalf("focusList %v focused %v input %q", h.m.focusList, h.m.input.Focused(), h.m.input.Value())
	}
}

// finishSubagent reports a subagent run finished and applies the event.
func finishSubagent(h *harness, id, name string) {
	h.m.params.Sink(event(id, "p", name, agent.EventRunFinished, took(time.Second, false)))
	h.send(tickMsg{turn: h.m.turn})
}

func TestCancelledTurnSelectsFirstRemainingRun(t *testing.T) {
	h := runningHarness(t)
	finishSubagent(h, subA, "explorer")
	h.send(keyDownMsg)
	h.send(keyDownMsg)
	h.send(keyEnterMsg)
	if h.m.selected != subB || h.m.detail != subB {
		t.Fatalf("selected %q detail %q", h.m.selected, h.m.detail)
	}
	h.send(turnDoneMsg{turn: h.m.turn, err: context.Canceled})
	if h.m.selected != subA || h.m.detail != "" || !h.m.focusList {
		t.Fatalf("selected %q detail %q focusList %v", h.m.selected, h.m.detail, h.m.focusList)
	}
}

func TestCancelledTurnWithoutRunsReturnsToInput(t *testing.T) {
	h := runningHarness(t)
	h.send(keyDownMsg)
	h.send(keyEnterMsg)
	h.send(turnDoneMsg{turn: h.m.turn, err: context.Canceled})
	if h.m.focusList || !h.m.input.Focused() || h.m.selected != "" || h.m.detail != "" {
		t.Fatalf("focusList %v selected %q detail %q", h.m.focusList, h.m.selected, h.m.detail)
	}
	h.send(keyEnterMsg)
	if h.m.focusList || h.m.running || len(h.srv.Requests()) != 0 {
		t.Fatalf("enter after the cancellation: focusList %v running %v", h.m.focusList, h.m.running)
	}
}

func TestEnteringListClosesDetailOfAnotherRun(t *testing.T) {
	h := runningHarness(t)
	h.send(keyDownMsg)
	h.send(keyDownMsg)
	h.send(keyEnterMsg)
	h.send(keyUpMsg)
	h.send(keyUpMsg)
	if h.m.focusList || h.m.detail != subB {
		t.Fatalf("focusList %v detail %q", h.m.focusList, h.m.detail)
	}
	h.send(keyDownMsg)
	if h.m.selected != subA || h.m.detail != "" {
		t.Fatalf("selected %q detail %q", h.m.selected, h.m.detail)
	}

	h.send(keyEnterMsg)
	h.send(keyUpMsg)
	h.send(keyDownMsg)
	if h.m.selected != subA || h.m.detail != subA {
		t.Fatalf("detail of the selected run was closed: selected %q detail %q", h.m.selected, h.m.detail)
	}
}

func TestSanitizeDropsC1Controls(t *testing.T) {
	const c1 = "\u0080\u009b\u009d\u009f"
	if got := sanitize("a" + c1 + "b c\u009bd\u009de"); got != "ab cde" {
		t.Fatalf("sanitize %q", got)
	}
}

func TestCancelledSubagentGetsItsFinishLine(t *testing.T) {
	s := newScript(t)
	s.emit(runA, agent.EventRunStarted)
	s.emit(runA, agent.EventRunFinished, took(time.Second, true))
	end, _ := s.r.EndTurn(context.Canceled)
	got := plainAll(append(s.lines, end...))
	want := []string{"explorer finished 1.0s · 0 tokens · 0 tools" + errorMarker, cancelledLine}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("lines %q, want %q", got, want)
	}
}
