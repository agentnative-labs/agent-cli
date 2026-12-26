package tui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
)

// selectExplorer starts the explorer run and moves the focus onto its row.
func selectExplorer(h *harness) {
	h.m.params.Sink(event(subA, "p", "explorer", agent.EventRunStarted))
	h.send(tickMsg{turn: h.m.turn})
	h.send(keyDownMsg)
}

func TestFullScreenWaitsForPrintAcknowledgement(t *testing.T) {
	h := runningHarness(t)
	h.send(tea.WindowSizeMsg{Width: 80, Height: 24})
	selectExplorer(h)
	h.acked()
	h.m.params.Sink(agent.Event{Kind: agent.EventWarning, Text: "in flight"})
	h.send(tickMsg{turn: h.m.turn})
	if h.m.printing != 1 {
		t.Fatalf("%d prints in flight, want 1", h.m.printing)
	}
	h.send(keyEnterMsg)
	if !h.m.full.on() || h.m.View().AltScreen {
		t.Fatalf("view on %v, alternate screen %v with a print in flight", h.m.full.on(), h.m.View().AltScreen)
	}
	for _, key := range []tea.KeyPressMsg{keyXMsg, keyEnterMsg, keyCtrlJMsg} {
		h.send(key)
	}
	if h.m.input.Value() != "" || !h.m.full.on() {
		t.Fatalf("keys reached the input %q or left the view", h.m.input.Value())
	}
	h.acked()
	if !h.m.View().AltScreen {
		t.Fatal("no alternate screen after the acknowledgement")
	}
}

func TestFullScreenNeedsThreeRows(t *testing.T) {
	h := runningHarness(t)
	h.send(tea.WindowSizeMsg{Width: 80, Height: fullMinHeight - 1})
	selectExplorer(h)
	h.send(keyEnterMsg)
	if h.m.full.on() || h.m.View().AltScreen {
		t.Fatalf("opened at %d rows", fullMinHeight-1)
	}
	h.send(tea.WindowSizeMsg{Width: 80, Height: fullMinHeight})
	h.send(keyEnterMsg)
	h.acked()
	if !h.m.View().AltScreen {
		t.Fatalf("not opened at %d rows", fullMinHeight)
	}
	h.m.params.Sink(event("p", "", testAgent, agent.EventTextDelta, text("held\n")))
	h.send(tickMsg{turn: h.m.turn})
	h.send(tea.WindowSizeMsg{Width: 80, Height: 1})
	if h.m.full.on() || h.m.View().AltScreen || len(h.m.pending) != 0 {
		t.Fatal("still shown after the terminal shrank to one row")
	}
	if !slices.Contains(plainAll(h.printed), "● held") {
		t.Fatalf("held lines not printed: %q", h.printed)
	}
}

// A submit held back for an attachment can start a turn while the view is shown; the view is left
// and what it held is printed before the new message.
func TestFullScreenLeftByHeldBackSubmit(t *testing.T) {
	clip, _ := threeImages(t)
	clip.gate = make(chan struct{})
	h := attachHarness(t, clip, llmtest.TextReply("ok"))
	h.send(tea.WindowSizeMsg{Width: 80, Height: 24})
	// A finished subagent keeps its row after its turn.
	h.m.running, h.m.cancel = true, func() {}
	h.m.reducer.StartTurn()
	h.m.params.Sink(event(subA, "p", "explorer", agent.EventRunFinished, took(time.Second, false)))
	h.send(tickMsg{turn: h.m.turn})
	h.send(turnDoneMsg{turn: h.m.turn})
	h.send(tea.PasteMsg{Content: "hi "})
	h.send(keyCtrlVMsg)
	h.send(keyEnterMsg)
	h.send(keyDownMsg)
	h.send(keyEnterMsg)
	if !h.m.full.on() || !h.m.attach.submitWhenReady {
		t.Fatalf("view on %v, submit held back %v", h.m.full.on(), h.m.attach.submitWhenReady)
	}
	// Stands in for a line produced while the view is shown.
	h.exec(h.m.printLines([]string{"held line"}))
	close(clip.gate)
	h.until("turn end", func() bool { return h.idle() && len(h.srv.Requests()) == 1 })
	if h.m.full.on() || len(h.m.pending) != 0 {
		t.Fatalf("view on %v, %d lines pending", h.m.full.on(), len(h.m.pending))
	}
	got := plainAll(h.printed)
	held := slices.Index(got, "held line")
	sent := slices.IndexFunc(got, func(l string) bool { return strings.HasPrefix(l, promptPrefix+"hi [Image #1]") })
	if held < 0 || sent < held {
		t.Fatalf("held line at %d, message at %d in %q", held, sent, got)
	}
}

// At the log cap every push drops lines from the front; the text in view stays until it is dropped itself.
func TestFullScreenHoldsPositionAtTheCap(t *testing.T) {
	h := openFull(t, 80, 12)
	// Two rows each at this width, so the offset must move by wrapped rows, not lines.
	wide := slices.Repeat([]string{strings.Repeat("w", 100)}, 5)
	h.say(append(wide, numbered(activityLogMax-len(wide))...)...)
	h.send(tea.KeyPressMsg{Code: tea.KeyHome})
	for range 2*len(wide) + 20 {
		h.send(keyDownMsg)
	}
	firstRow := func() string { return viewLines(h)[1] }
	if firstRow() != "line 20" {
		t.Fatalf("first row %q before the drop", firstRow())
	}
	more := func(n int) {
		lines := make([]string, n)
		for i := range lines {
			lines[i] = fmt.Sprintf("more %d", i)
		}
		h.say(lines...)
	}
	more(len(wide))
	if firstRow() != "line 20" {
		t.Fatalf("first row %q after dropping the wide lines", firstRow())
	}
	more(20)
	if firstRow() != "line 20" || h.m.full.vp.YOffset() != 0 {
		t.Fatalf("first row %q at offset %d with line 20 first in the log", firstRow(), h.m.full.vp.YOffset())
	}
	more(1)
	if firstRow() != "line 21" {
		t.Fatalf("first row %q after line 20 was dropped", firstRow())
	}
}
