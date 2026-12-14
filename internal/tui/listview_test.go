package tui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/semiherdogan/agent-cli/internal/agent"
)

// openDetail selects the explorer run and opens its activity, with a model set.
func openDetail(t *testing.T, width int) *harness {
	t.Helper()
	h := runningHarness(t)
	h.send(tea.WindowSizeMsg{Width: width, Height: 40})
	h.m.params.Sink(event(subA, "p", "explorer", agent.EventRunStarted, func(e *agent.Event) { e.Model = "fast" }))
	h.send(tickMsg{turn: h.m.turn})
	h.send(keyDownMsg)
	h.send(keyEnterMsg)
	return h
}

func (h *harness) streamLines(n int) {
	for i := range n {
		h.m.params.Sink(event(subA, "p", "explorer", agent.EventTextDelta, text(fmt.Sprintf("answer line %d\n", i))))
	}
	h.send(tickMsg{turn: h.m.turn})
}

func TestViewSelectedRowAndDetail(t *testing.T) {
	h := openDetail(t, 100)
	h.streamLines(3)
	h.m.params.Sink(event(subA, "p", "explorer", agent.EventTextDelta, text("partial")))
	h.send(tickMsg{turn: h.m.turn})

	raw := h.m.View().Content
	rows := rowTexts(h.m.reducer, h.clock.Now(), h.m.width)
	if !strings.Contains(raw, selectedStyle.Render(rows[1])) || strings.Contains(raw, selectedStyle.Render(rows[0])) {
		t.Fatalf("selected row not marked:\n%s", raw)
	}
	lines := viewLines(h)
	header, tail := detailOf(t, lines)
	if want := "explorer · fast · streaming · 6s · 0 tokens"; lines[header] != want {
		t.Fatalf("header %q, want %q", lines[header], want)
	}
	if !strings.HasPrefix(lines[header-1], "○ reviewer") {
		t.Fatalf("detail not directly under the list:\n%s", strings.Join(lines, "\n"))
	}
	if want := []string{"  answer line 0", "  answer line 1", "  answer line 2", "  partial"}; !slices.Equal(tail, want) {
		t.Fatalf("tail %q", tail)
	}
	t.Logf("live area with a detail view open:\n%s", strings.Join(lines, "\n"))
}

// detailOf finds the detail header in the rendered lines and returns its index and the lines after it.
func detailOf(t *testing.T, lines []string) (int, []string) {
	t.Helper()
	i := slices.IndexFunc(lines, func(l string) bool { return strings.HasPrefix(l, "explorer · fast") })
	if i < 0 {
		t.Fatalf("no detail header:\n%s", strings.Join(lines, "\n"))
	}
	return i, lines[i+1:]
}

func TestViewDetailTailBoundAndLiveUpdate(t *testing.T) {
	h := openDetail(t, 100)
	h.streamLines(30)
	_, tail := detailOf(t, viewLines(h))
	if len(tail) != detailMaxLines || tail[len(tail)-1] != "  answer line 29" {
		t.Fatalf("tail of %d lines, last %q", len(tail), tail[len(tail)-1])
	}
	h.streamLines(1)
	if _, tail = detailOf(t, viewLines(h)); tail[len(tail)-1] != "  answer line 0" {
		t.Fatalf("no live update: %q", tail[len(tail)-1])
	}
}

func TestViewDetailFitsNarrowWidth(t *testing.T) {
	h := openDetail(t, 24)
	h.m.params.Sink(event(subA, "p", "explorer", agent.EventTextDelta, text(strings.Repeat("w", 80)+"\n")))
	h.send(tickMsg{turn: h.m.turn})
	for _, line := range viewLines(h) {
		if w := lipgloss.Width(line); w > 24 {
			t.Fatalf("line wider than 24 (%d): %q", w, line)
		}
	}
}

func TestViewListHiddenIdleUnlessFocused(t *testing.T) {
	h := runningHarness(t)
	h.m.params.Sink(event(subA, "p", "explorer", agent.EventRunFinished, took(2*time.Second, false)))
	h.send(tickMsg{turn: h.m.turn})
	h.m.Update(turnDoneMsg{turn: h.m.turn})
	if strings.ContainsAny(strings.Join(viewLines(h), ""), markerDone+markerSub+markerPrimary) {
		t.Fatal("agent list shown while idle without focus")
	}
	h.send(keyDownMsg)
	if got := strings.Join(viewLines(h), "\n"); !strings.Contains(got, markerDone+" explorer  finished  2.0s") || strings.Contains(got, "reviewer") {
		t.Fatalf("idle list with focus:\n%s", got)
	}
}
