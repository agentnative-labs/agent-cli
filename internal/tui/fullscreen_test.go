package tui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/agentnative-labs/agent-cli/internal/agent"
)

var (
	keyLeftMsg  = tea.KeyPressMsg{Code: tea.KeyLeft}
	keyRightMsg = tea.KeyPressMsg{Code: tea.KeyRight}
)

// openFull selects the explorer run (model fast, label "scan files") and opens its full-screen view.
func openFull(t *testing.T, width, height int) *harness {
	t.Helper()
	h := runningHarness(t)
	h.send(tea.WindowSizeMsg{Width: width, Height: height})
	h.m.params.Sink(event(subA, "p", "explorer", agent.EventRunStarted, func(e *agent.Event) { e.Model, e.Label = "fast", "scan files" }))
	h.send(tickMsg{turn: h.m.turn})
	h.send(keyDownMsg)
	h.send(keyEnterMsg)
	if !h.m.full.on() {
		t.Fatal("enter did not open the full-screen view")
	}
	h.acked()
	return h
}

// acked handles messages until every print is acknowledged, after which the view uses the alternate screen.
func (h *harness) acked() {
	h.t.Helper()
	h.until("print acknowledgements", func() bool { return h.m.printing == 0 })
}

// say adds text lines to the explorer's log and applies them on a tick.
func (h *harness) say(lines ...string) { h.sayAs(subA, "explorer", lines...) }

func (h *harness) sayAs(run, name string, lines ...string) {
	for _, l := range lines {
		h.m.params.Sink(event(run, "p", name, agent.EventTextDelta, text(l+"\n")))
	}
	h.send(tickMsg{turn: h.m.turn})
}

func numbered(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("line %d", i)
	}
	return out
}

func TestFullScreenViewAndInlineViewModes(t *testing.T) {
	h := openFull(t, 80, 24)
	h.say("found the **handler**", "`x.go` validates tokens")
	h.m.params.Sink(event(subA, "p", "explorer", agent.EventTextDelta, text("partial")))
	h.send(tickMsg{turn: h.m.turn})

	v := h.m.View()
	if !v.AltScreen || v.MouseMode != tea.MouseModeCellMotion {
		t.Fatalf("full-screen view: alt screen %v, mouse mode %v", v.AltScreen, v.MouseMode)
	}
	lines := viewLines(h)
	if len(lines) != 24 {
		t.Fatalf("%d rows, want 24", len(lines))
	}
	if !strings.HasPrefix(lines[0], "○ explorer · fast  scan files  2 tools") || !strings.HasSuffix(lines[0], " 0 tokens") {
		t.Fatalf("header %q", lines[0])
	}
	if want := []string{"found the handler", "x.go validates tokens", "partial"}; !slices.Equal(lines[1:4], want) {
		t.Fatalf("content %q", lines[1:4])
	}
	if lines[23] != footerHint {
		t.Fatalf("footer %q", lines[23])
	}
	if got, _ := h.m.reducer.find(subA).log.tail(activityLogMax); !slices.Equal(plainAll(got), lines[1:4]) {
		t.Fatalf("view %q differs from the log %q", lines[1:4], got)
	}
	t.Logf("full-screen view at 80x24:\n%s", strings.Join(lines, "\n"))

	h.send(keyEscMsg)
	if v := h.m.View(); v.AltScreen || v.MouseMode != tea.MouseModeNone {
		t.Fatalf("inline view: alt screen %v, mouse mode %v", v.AltScreen, v.MouseMode)
	}
}

func TestFullScreenHeaderStatesAndNarrowWidths(t *testing.T) {
	h := openFull(t, 80, 24)
	h.m.params.Sink(event(subA, "p", "explorer", agent.EventUsage, tokens(51_900)))
	h.m.params.Sink(event(subA, "p", "explorer", agent.EventRunFinished, took(26*time.Second, false)))
	h.send(tickMsg{turn: h.m.turn})
	if got := viewLines(h)[0]; !strings.HasPrefix(got, "✓ explorer · fast  scan files  finished  26s") || !strings.HasSuffix(got, "51.9k tokens") {
		t.Fatalf("finished header %q", got)
	}
	h.m.params.Sink(event(subB, "p", "reviewer", agent.EventRunFinished, took(4*time.Second, true)))
	h.send(tickMsg{turn: h.m.turn})
	h.send(keyRightMsg)
	if got := viewLines(h)[0]; !strings.HasPrefix(got, "✗ reviewer") || !strings.Contains(got, "failed  4s") {
		t.Fatalf("failed header %q", got)
	}

	for _, width := range []int{60, 40, 24, 12} {
		h.send(tea.WindowSizeMsg{Width: width, Height: 24})
		for i, line := range viewLines(h) {
			if w := lipgloss.Width(line); w > width {
				t.Fatalf("width %d: row %d is %d wide: %q", width, i, w, line)
			}
		}
		if got := viewLines(h)[0]; width >= 24 && !strings.HasPrefix(got, "✗ reviewer") {
			t.Fatalf("width %d: header lost its head: %q", width, got)
		}
	}
}

func TestFullScreenFollowsTailAndHoldsPosition(t *testing.T) {
	h := openFull(t, 80, 12)
	vp := &h.m.full.vp
	h.say(numbered(30)...)
	if !vp.AtBottom() || viewLines(h)[10] != "line 29" {
		t.Fatalf("not following the tail: row %q", viewLines(h)[10])
	}

	h.send(tea.KeyPressMsg{Code: tea.KeyPgUp})
	held := vp.YOffset()
	if vp.AtBottom() {
		t.Fatal("pgup stayed at the bottom")
	}
	h.say("more 1", "more 2")
	if vp.YOffset() != held || vp.AtBottom() {
		t.Fatalf("offset %d after new lines, held %d", vp.YOffset(), held)
	}

	h.send(tea.KeyPressMsg{Code: tea.KeyEnd})
	if !vp.AtBottom() || viewLines(h)[10] != "more 2" {
		t.Fatal("end did not go to the bottom")
	}
	h.say("more 3")
	if viewLines(h)[10] != "more 3" {
		t.Fatal("not following after end")
	}

	h.send(tea.KeyPressMsg{Code: tea.KeyHome})
	if vp.YOffset() != 0 || viewLines(h)[1] != "line 0" {
		t.Fatalf("home: offset %d", vp.YOffset())
	}
	h.send(keyDownMsg)
	if vp.YOffset() != 1 {
		t.Fatalf("down: offset %d", vp.YOffset())
	}
	h.send(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	if vp.YOffset() != 1+vp.MouseWheelDelta {
		t.Fatalf("wheel: offset %d", vp.YOffset())
	}
}

func TestFullScreenResizeKeepsTail(t *testing.T) {
	h := openFull(t, 80, 12)
	h.say(numbered(30)...)
	h.send(tea.WindowSizeMsg{Width: 20, Height: 8})
	lines := viewLines(h)
	if len(lines) != 8 || lines[6] != "line 29" {
		t.Fatalf("after resize: %d rows, last content %q", len(lines), lines[6])
	}
	if h.m.reducer.width != 20 {
		t.Fatalf("reducer width %d", h.m.reducer.width)
	}
}

// Every push hands the viewport a fresh copy of the log, so the backing array of the content last
// pushed tells whether a push happened.
func TestFullScreenPushesOnlyChangedLogs(t *testing.T) {
	h := openFull(t, 80, 12)
	h.say("start")
	pushed := func() *string { return &h.m.full.lines[0] }
	base := pushed()
	for range 3 {
		h.send(tickMsg{turn: h.m.turn})
	}
	if pushed() != base {
		t.Fatal("pushed on idle ticks")
	}
	h.say("a", "b")
	next := pushed()
	if next == base || len(h.m.full.lines) != 3 {
		t.Fatalf("no push for new lines: %q", h.m.full.lines)
	}
	h.send(tickMsg{turn: h.m.turn})
	// Another run's lines do not touch the viewed log.
	h.sayAs(subB, "reviewer", "elsewhere")
	if pushed() != next {
		t.Fatal("pushed for another run's lines")
	}
}

func TestFullScreenTranscriptBound(t *testing.T) {
	h := openFull(t, 80, 12)
	h.say(numbered(activityLogMax + 100)...)
	if n := h.m.full.vp.TotalLineCount(); n != activityLogMax {
		t.Fatalf("%d lines in the viewport, want %d", n, activityLogMax)
	}
	if got := viewLines(h); got[1] == "line 0" || got[10] != fmt.Sprintf("line %d", activityLogMax+99) {
		t.Fatalf("bound not applied: first %q last %q", got[1], got[10])
	}
}
