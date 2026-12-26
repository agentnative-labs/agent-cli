package tui

import (
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
)

// the harness fails the test on any print while the view is shown, so these only check what arrives after.
func TestFullScreenHoldsPrintsUntilLeft(t *testing.T) {
	h := openFull(t, 80, 24)
	before, calls := len(h.printed), h.prints
	sink := h.m.params.Sink
	sink(event("p", "", testAgent, agent.EventTextDelta, text("primary text\n")))
	sink(event("p", "", testAgent, agent.EventToolFinished, call("t1", "read", "x.go"), took(time.Second, false)))
	sink(event(subA, "p", "explorer", agent.EventRunFinished, took(2*time.Second, false)))
	sink(agent.Event{Kind: agent.EventWarning, Text: "config broke"})
	h.send(tickMsg{turn: h.m.turn})
	h.send(turnDoneMsg{turn: h.m.turn})
	if len(h.printed) != before || h.prints != calls || len(h.m.pending) == 0 {
		t.Fatalf("printed %q while shown, %d pending", h.printed[before:], len(h.m.pending))
	}
	if !h.m.full.on() || !h.m.View().AltScreen {
		t.Fatal("the finished run's view did not stay after the turn")
	}

	h.send(keyEscMsg)
	if h.prints != calls+1 || len(h.m.pending) != 0 {
		t.Fatalf("%d print calls on leaving, %d still pending", h.prints-calls, len(h.m.pending))
	}
	got := plainAll(h.printed[before:])
	wantOrder := []string{"● primary text", "read      x.go  1.0s", "✓ explorer · scan files · 2.0s · 0 tokens · 0 tools", "warning: config broke", "12m06s"}
	at := -1
	for _, want := range wantOrder {
		i := slices.IndexFunc(got, func(l string) bool { return strings.Contains(l, want) })
		if i <= at {
			t.Fatalf("%q at %d after %d in %q", want, i, at, got)
		}
		if n := strings.Count(strings.Join(got, "\n"), want); n != 1 {
			t.Fatalf("%q printed %d times in %q", want, n, got)
		}
		at = i
	}

	h.send(keyDownMsg)
	h.send(keyEnterMsg)
	h.send(keyEscMsg)
	if h.prints != calls+1 || len(h.printed) != before+len(got) {
		t.Fatalf("held lines printed again: %q", h.printed[before+len(got):])
	}
}

func TestFullScreenTurnEndsWhileShown(t *testing.T) {
	rec := &fakeRecorder{}
	h := newHarnessWith(t, Options{Recorder: rec}, nil, slowCall("c1"))
	h.submit("go")
	h.waitSlowTool()
	h.m.params.Sink(event(subA, "p", "explorer", agent.EventRunStarted))
	h.send(tickMsg{turn: h.m.turn})
	h.send(keyDownMsg)
	h.send(keyEnterMsg)
	h.m.params.Sink(event(subA, "p", "explorer", agent.EventRunFinished, took(time.Second, false)))
	calls := h.prints
	h.m.cancelTurn()
	h.until("turn end", h.idle)
	if rec.saves != 1 || h.m.progress {
		t.Fatalf("saves %d, progress still marked %v", rec.saves, h.m.progress)
	}
	if h.prints != calls || !h.m.full.on() {
		t.Fatalf("turn end printed %d times or left the view", h.prints-calls)
	}
	if got := plainAll(h.m.pending); len(got) < 2 || got[len(got)-2] != cancelledLine || !strings.HasSuffix(got[len(got)-1], "s") {
		t.Fatalf("pending %q", got)
	}
	h.send(keyCtrlCMsg)
	if got := plainAll(h.printed); got[len(got)-2] != cancelledLine || h.prints != calls+1 {
		t.Fatalf("printed %q in %d calls", got, h.prints-calls)
	}
}

func TestFullScreenQuitLeavesTheViewFirst(t *testing.T) {
	h := openFull(t, 80, 24)
	h.m.params.Sink(event("p", "", testAgent, agent.EventTextDelta, text("held\n")))
	h.send(tickMsg{turn: h.m.turn})
	msg := h.m.quitFilter(h.m, tea.QuitMsg{})
	if _, ok := msg.(leaveQuitMsg); !ok {
		t.Fatalf("quit while shown became %T", msg)
	}
	_, cmd := h.m.Update(msg)
	if h.m.full.on() || h.m.View().AltScreen || len(h.m.pending) != 0 {
		t.Fatal("still on the full-screen view after the quit message")
	}
	if !slices.Contains(plainAll(h.printed), "● held") {
		t.Fatalf("held lines not printed: %q", h.printed)
	}
	h.handle(cmd())
	if !h.quit {
		t.Fatal("no quit command after leaving")
	}
	if _, ok := h.m.quitFilter(h.m, tea.QuitMsg{}).(tea.QuitMsg); !ok {
		t.Fatal("an inline quit was rewritten")
	}
}

func TestFullScreenInterruptLeavesTheViewFirst(t *testing.T) {
	h := openFull(t, 80, 24)
	h.m.params.Sink(event("p", "", testAgent, agent.EventTextDelta, text("held\n")))
	h.send(tickMsg{turn: h.m.turn})
	msg, ok := h.m.quitFilter(h.m, tea.InterruptMsg{}).(leaveQuitMsg)
	if !ok {
		t.Fatalf("interrupt while shown became %T", msg)
	}
	_, cmd := h.m.Update(msg)
	if h.m.full.on() || !slices.Contains(plainAll(h.printed), "● held") {
		t.Fatalf("view on %v, printed %q", h.m.full.on(), h.printed)
	}
	if final := msg.final(); final != (tea.InterruptMsg{}) || h.m.quitFilter(h.m, final) != final {
		t.Fatalf("final %T is not an interrupt let through", final)
	}
	if cmd == nil {
		t.Fatal("no command after leaving")
	}
}

func TestFullScreenQuitWithAFinishedTurnPrintsEverything(t *testing.T) {
	h := newHarness(t, llmtest.TextReply("unused"))
	h.m.running, h.m.cancel = true, func() {}
	h.m.reducer.StartTurn()
	h.m.params.Sink(event(subA, "p", "explorer", agent.EventRunFinished, took(time.Second, false)))
	h.send(tickMsg{turn: h.m.turn})
	h.send(keyDownMsg)
	h.send(keyEnterMsg)
	h.m.quitting = true
	h.send(turnDoneMsg{turn: h.m.turn})
	if !h.m.full.on() {
		t.Fatal("view left before the quit")
	}
	h.handle(h.m.quitFilter(h.m, tea.QuitMsg{}))
	if h.m.full.on() || len(h.m.pending) != 0 || !plainContains(h.printed, "0.0s") {
		t.Fatalf("printed %q", h.printed)
	}
}

func plainContains(lines []string, sub string) bool {
	return slices.ContainsFunc(plainAll(lines), func(l string) bool { return strings.Contains(l, sub) })
}
