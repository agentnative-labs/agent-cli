package tui

import (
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
