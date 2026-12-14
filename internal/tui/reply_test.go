package tui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/semiherdogan/agent-cli/internal/agent"
)

const replyWidth = 60

// replyHarness is a running turn that has not streamed anything yet.
func replyHarness(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	h.m.running, h.m.cancel = true, func() {}
	h.send(tea.WindowSizeMsg{Width: replyWidth, Height: 20})
	h.m.reducer.StartTurn()
	return h
}

func TestReplyLineBeforeText(t *testing.T) {
	h := replyHarness(t)
	h.clock.advance(2 * time.Second)
	lines := viewLines(h)
	if want := spinnerFrame(0) + " " + phaseWaiting + "  2.0s"; lines[0] != want {
		t.Fatalf("reply line %q, want %q", lines[0], want)
	}
	if !allRule(lines[1], replyWidth) {
		t.Fatalf("reply line not above the top rule:\n%s", strings.Join(lines, "\n"))
	}
}

func TestReplyLineSpinnerAdvancesAndResets(t *testing.T) {
	h := replyHarness(t)
	for i := 1; i <= 2; i++ {
		h.send(tickMsg{turn: h.m.turn})
		if got := viewLines(h)[0]; !strings.HasPrefix(got, spinnerFrame(i)+" ") {
			t.Fatalf("after %d ticks: %q", i, got)
		}
	}
	h.m.running, h.m.frame = false, 7
	h.submit("hi")
	if h.m.frame != 0 {
		t.Fatalf("frame %d after turn start", h.m.frame)
	}
}

func TestReplyLineHiddenWhileTailStreams(t *testing.T) {
	h := replyHarness(t)
	h.m.params.Sink(event("p", "", testAgent, agent.EventTextDelta, text("partial")))
	h.send(tickMsg{turn: h.m.turn})
	lines := viewLines(h)
	if lines[0] != "partial" || !allRule(lines[1], replyWidth) {
		t.Fatalf("tail not shown alone:\n%s", strings.Join(lines, "\n"))
	}
	if strings.Contains(strings.Join(lines[:2], ""), spinnerFrame(1)) {
		t.Fatal("spinner shown with a tail")
	}
}

func TestReplyLineShowsToolAfterCompletedLine(t *testing.T) {
	h := replyHarness(t)
	sink := h.m.params.Sink
	sink(event("p", "", testAgent, agent.EventTextDelta, text("done line\n")))
	sink(event("p", "", testAgent, agent.EventToolStarted, call("c1", "read", "x.go")))
	h.send(tickMsg{turn: h.m.turn})
	h.clock.advance(3 * time.Second)
	if got, want := viewLines(h)[0], spinnerFrame(1)+" read: x.go  3.0s"; got != want {
		t.Fatalf("reply line %q, want %q", got, want)
	}
}

func TestReplyLineElapsedContinuousAcrossFirstEvent(t *testing.T) {
	h := replyHarness(t)
	h.clock.advance(2 * time.Second)
	h.m.params.Sink(event("p", "", testAgent, agent.EventWaiting))
	h.clock.advance(time.Second)
	h.send(tickMsg{turn: h.m.turn})
	if got, want := viewLines(h)[0], spinnerFrame(1)+" "+phaseWaiting+"  3.0s"; got != want {
		t.Fatalf("reply line %q, want %q", got, want)
	}
}

func TestReplyLineAbsentAfterPrimaryFinished(t *testing.T) {
	h := replyHarness(t)
	h.m.params.Sink(event("p", "", testAgent, agent.EventRunFinished))
	h.send(tickMsg{turn: h.m.turn})
	if !h.m.running {
		t.Fatal("turn ended early")
	}
	if first := viewLines(h)[0]; !allRule(first, replyWidth) {
		t.Fatalf("reply line shown after the primary finished: %q", first)
	}
}

func TestReplyLineAbsentAfterTurnEnds(t *testing.T) {
	for name, err := range map[string]error{"cancelled": context.Canceled, "error": errors.New("boom")} {
		t.Run(name, func(t *testing.T) {
			h := replyHarness(t)
			failed := func(e *agent.Event) { e.IsError = !errors.Is(err, context.Canceled) }
			h.m.params.Sink(event("p", "", testAgent, agent.EventRunFinished, failed))
			h.send(tickMsg{turn: h.m.turn})
			if !h.m.running {
				t.Fatal("turn ended early")
			}
			if first := viewLines(h)[0]; !allRule(first, replyWidth) {
				t.Fatalf("reply line shown after the primary finished: %q", first)
			}
			h.send(turnDoneMsg{turn: h.m.turn, err: err})
			if first := viewLines(h)[0]; !allRule(first, replyWidth) {
				t.Fatalf("reply line shown after the turn ended: %q", first)
			}
		})
	}
}

func TestReplyLineWaitsAgainOnNextTurn(t *testing.T) {
	h := replyHarness(t)
	h.m.params.Sink(event("p", "", testAgent, agent.EventRunFinished))
	h.send(tickMsg{turn: h.m.turn})
	h.send(turnDoneMsg{turn: h.m.turn})
	h.submit("again")
	if !h.m.running {
		t.Fatal("second turn did not start")
	}
	if want := spinnerFrame(0) + " " + phaseWaiting + "  0.0s"; viewLines(h)[0] != want {
		t.Fatalf("reply line %q, want %q", viewLines(h)[0], want)
	}
}

func TestReplyLineAbsentWhenIdle(t *testing.T) {
	h := newHarness(t)
	h.send(tea.WindowSizeMsg{Width: replyWidth, Height: 20})
	if first := viewLines(h)[0]; !allRule(first, replyWidth) {
		t.Fatalf("first idle line is not the top rule: %q", first)
	}
}

func TestReplyLineTruncatesToWidth(t *testing.T) {
	h := replyHarness(t)
	h.send(tea.WindowSizeMsg{Width: 12, Height: 20})
	line := viewLines(h)[0]
	if w := lipgloss.Width(line); w != 12 || !strings.HasPrefix(line, spinnerFrame(0)+" waiting") {
		t.Fatalf("reply line %q is %d wide", line, w)
	}
}
