package tui

import (
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
)

const (
	subA = "a"
	subB = "b"
)

func TestDownEntersListOnlyFromLastInputLine(t *testing.T) {
	h := runningHarness(t)
	h.send(tea.PasteMsg{Content: "a"})
	h.send(keyCtrlJMsg)
	h.send(tea.PasteMsg{Content: "b"})
	h.send(keyUpMsg)
	if h.m.input.Line() != 0 {
		t.Fatalf("cursor on line %d", h.m.input.Line())
	}
	h.send(keyDownMsg)
	if h.m.focusList || h.m.input.Line() != 1 {
		t.Fatalf("down on the first line: focusList %v, cursor line %d", h.m.focusList, h.m.input.Line())
	}
	h.send(keyDownMsg)
	if !h.m.focusList || h.m.selected != subA || h.m.input.Focused() {
		t.Fatalf("focusList %v selected %q input focused %v", h.m.focusList, h.m.selected, h.m.input.Focused())
	}

	empty := runningHarness(t)
	empty.send(keyDownMsg)
	if !empty.m.focusList {
		t.Fatal("down with an empty input did not enter the list")
	}

	idle := newHarness(t)
	idle.send(tea.PasteMsg{Content: "a"})
	idle.send(keyCtrlJMsg)
	idle.send(tea.PasteMsg{Content: "b"})
	idle.send(keyUpMsg)
	idle.send(keyDownMsg)
	if idle.m.focusList || idle.m.input.Line() != 1 {
		t.Fatalf("down without subagents: focusList %v, cursor line %d", idle.m.focusList, idle.m.input.Line())
	}
}

func TestListSelectionBoundsAndLeave(t *testing.T) {
	h := runningHarness(t)
	h.send(keyDownMsg)
	for _, step := range []struct {
		key  tea.KeyPressMsg
		want string
	}{{keyDownMsg, subB}, {keyDownMsg, subB}, {keyUpMsg, subA}} {
		h.send(step.key)
		if h.m.selected != step.want || !h.m.focusList {
			t.Fatalf("selected %q focusList %v, want %q", h.m.selected, h.m.focusList, step.want)
		}
	}
	h.send(keyUpMsg)
	if h.m.focusList || !h.m.input.Focused() {
		t.Fatal("up on the first row did not return to the input")
	}
}

func TestListEnterAndEscPrecedence(t *testing.T) {
	h := runningHarness(t)
	cancelled := 0
	h.m.cancel = func() { cancelled++ }
	h.send(keyDownMsg)
	h.send(keyEnterMsg)
	if h.m.full.run != subA || !h.m.running || len(h.srv.Requests()) != 0 {
		t.Fatalf("enter: full-screen run %q", h.m.full.run)
	}
	h.send(keyEscMsg)
	if h.m.full.on() || !h.m.focusList || h.m.selected != subA {
		t.Fatalf("first esc: run %q focusList %v selected %q", h.m.full.run, h.m.focusList, h.m.selected)
	}
	h.send(keyEscMsg)
	if h.m.focusList || cancelled != 0 {
		t.Fatalf("second esc: focusList %v, cancelled %d", h.m.focusList, cancelled)
	}
	h.send(keyEscMsg)
	if cancelled != 1 {
		t.Fatalf("esc from the input cancelled %d times", cancelled)
	}
}

func TestPrintableKeyReturnsToInput(t *testing.T) {
	h := runningHarness(t)
	h.send(keyDownMsg)
	h.send(keyXMsg)
	if h.m.focusList || h.m.input.Value() != "x" {
		t.Fatalf("focusList %v input %q", h.m.focusList, h.m.input.Value())
	}
}

func TestSelectionFollowsRunNotRow(t *testing.T) {
	h := runningHarness(t)
	h.send(keyDownMsg)
	h.send(keyDownMsg)
	sink := h.m.params.Sink
	sink(event(subA, "p", "explorer", agent.EventToolFinished, call("a1", "read", "x.go"), took(time.Second, false)))
	sink(event(subA, "p", "explorer", agent.EventRunFinished, took(time.Second, false)))
	sink(event("c", "p", "worker", agent.EventRunStarted))
	h.send(tickMsg{turn: h.m.turn})
	if h.m.selected != subB {
		t.Fatalf("selected %q", h.m.selected)
	}
	h.send(keyUpMsg)
	if h.m.selected != subA {
		t.Fatalf("up from the second row selected %q", h.m.selected)
	}
	if ids := h.m.reducer.Subagents(); len(ids) != 3 || ids[2] != "c" {
		t.Fatalf("subagents %q", ids)
	}
}

func TestFinishedRunViewableAfterTurnUntilNextSubmit(t *testing.T) {
	h := runningHarness(t, llmtest.TextReply("ok"))
	h.m.params.Sink(event(subA, "p", "explorer", agent.EventRunFinished, took(time.Second, false)))
	h.send(tickMsg{turn: h.m.turn})
	h.send(keyDownMsg)
	h.send(keyEnterMsg)
	h.m.Update(turnDoneMsg{turn: h.m.turn})
	h.acked()
	if h.m.running || !h.m.focusList || h.m.full.run != subA || !h.m.View().AltScreen {
		t.Fatalf("after the turn: running %v focusList %v run %q", h.m.running, h.m.focusList, h.m.full.run)
	}

	h.send(keyEscMsg)
	h.send(keyEscMsg)
	h.submit("next")
	if h.m.full.on() || h.m.selected != "" || h.m.focusList || len(h.m.reducer.Subagents()) != 0 {
		t.Fatal("list state survived the next submit")
	}
	h.until("next turn", h.idle)
}
