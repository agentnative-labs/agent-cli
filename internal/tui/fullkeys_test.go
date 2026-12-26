package tui

import (
	"slices"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/agentnative-labs/agent-cli/internal/agent"
)

func TestFullScreenArrowsCycleThroughRowsAndWrap(t *testing.T) {
	h := openFull(t, 80, 12)
	h.m.params.Sink(event(subA, "p", "explorer", agent.EventRunFinished, took(time.Second, false)))
	h.m.params.Sink(event("c", "p", "worker", agent.EventRunStarted))
	h.m.params.Sink(event("c", "p", "worker", agent.EventRunFinished, took(time.Second, false)))
	h.sayAs(subB, "reviewer", "from b")
	h.sayAs("c", "worker", "from c")
	h.say("from a")

	step := func(key tea.KeyPressMsg, run, content string) {
		t.Helper()
		h.send(key)
		if h.m.full.run != run || h.m.selected != run {
			t.Fatalf("viewing %q, selected %q, want %q", h.m.full.run, h.m.selected, run)
		}
		if got := viewLines(h)[1]; got != content {
			t.Fatalf("content %q, want %q", got, content)
		}
	}
	step(keyRightMsg, subB, "from b")
	step(keyRightMsg, "c", "from c")
	step(keyRightMsg, subA, "from a")
	step(keyLeftMsg, "c", "from c")
	step(keyLeftMsg, subB, "from b")
	step(keyLeftMsg, subA, "from a")
	if !h.m.full.vp.AtBottom() {
		t.Fatal("switching did not start at the end of the transcript")
	}
}

func TestFullScreenEscAndCtrlCReturnToTheList(t *testing.T) {
	for name, key := range map[string]tea.KeyPressMsg{"esc": keyEscMsg, "ctrl+c": keyCtrlCMsg} {
		t.Run(name, func(t *testing.T) {
			h := openFull(t, 80, 12)
			cancelled := 0
			h.m.cancel = func() { cancelled++ }
			h.send(keyRightMsg)
			h.send(key)
			if h.m.full.on() || !h.m.focusList || h.m.selected != subB || h.m.input.Focused() {
				t.Fatalf("viewing %q focusList %v selected %q", h.m.full.run, h.m.focusList, h.m.selected)
			}
			if cancelled != 0 || h.quit || !h.m.running || h.m.quitting {
				t.Fatalf("cancelled %d, quit %v, running %v, quitting %v", cancelled, h.quit, h.m.running, h.m.quitting)
			}
		})
	}
}

func TestFullScreenIgnoresOtherKeysAndPastes(t *testing.T) {
	h := openFull(t, 80, 12)
	h.m.attach.clip = &fakeClipboard{block: true}
	h.say(numbered(40)...)
	offset, turn := h.m.full.vp.YOffset(), h.m.turn
	for _, msg := range []tea.Msg{
		keyXMsg, tea.KeyPressMsg{Code: 'q', Text: "q"}, tea.KeyPressMsg{Code: 'k', Text: "k"}, tea.KeyPressMsg{Code: tea.KeySpace, Text: " "},
		keyEnterMsg, keyCtrlDMsg, keyCtrlJMsg, keyCtrlVMsg, tea.KeyPressMsg{Code: tea.KeyTab},
		tea.PasteMsg{Content: "pasted"}, tea.PasteMsg{}, tea.PasteMsg{Content: "/tmp/image.png"},
		tea.MouseClickMsg{Button: tea.MouseLeft},
	} {
		h.send(msg)
	}
	if h.m.input.Value() != "" || h.m.attach.busy != 0 || h.m.attach.pending() {
		t.Fatalf("input %q, %d attachments started", h.m.input.Value(), h.m.attach.busy)
	}
	if !h.m.full.on() || h.m.full.run != subA || h.m.full.vp.YOffset() != offset || h.quit || h.m.quitting || h.m.turn != turn {
		t.Fatalf("state changed: run %q offset %d (was %d) quit %v turn %d", h.m.full.run, h.m.full.vp.YOffset(), offset, h.quit, h.m.turn)
	}
	if len(h.srv.Requests()) != 0 || len(h.printed) != 1 {
		t.Fatalf("%d requests, printed %q", len(h.srv.Requests()), h.printed)
	}
}

func TestFullScreenRunGoneLeavesTheView(t *testing.T) {
	h := openFull(t, 80, 12)
	h.m.params.Sink(event("p", "", testAgent, agent.EventTextDelta, text("kept for later\n")))
	h.send(tickMsg{turn: h.m.turn})
	// The turn ends while the explorer is still running, so its run is dropped.
	h.send(turnDoneMsg{turn: h.m.turn})
	if h.m.full.on() || h.m.View().AltScreen {
		t.Fatal("view of a dropped run stayed")
	}
	if !slices.Contains(plainAll(h.printed), "● kept for later") {
		t.Fatalf("held lines not printed on leaving: %q", h.printed)
	}
}
