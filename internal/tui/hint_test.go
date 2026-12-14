package tui

import (
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/semiherdogan/agent-cli/internal/agent"
)

const (
	hintInput = "↓ agents"
	hintList  = "↑/↓ select · enter view · esc back"
)

func TestHintLineByFocus(t *testing.T) {
	h := runningHarness(t)
	h.send(tea.WindowSizeMsg{Width: 100, Height: 30})
	lines := viewLines(h)
	i := slices.Index(lines, hintInput)
	if i < 1 || lines[i-1] != "" || !strings.HasPrefix(lines[i+1], "  ● tester") {
		t.Fatalf("hint with focus in the input:\n%s", strings.Join(lines, "\n"))
	}
	h.send(keyDownMsg)
	lines = viewLines(h)
	i = slices.Index(lines, hintList)
	if i < 1 || lines[i-1] != "" || !strings.HasPrefix(lines[i+1], "  ● tester") || slices.Contains(lines, hintInput) {
		t.Fatalf("hint with focus in the list:\n%s", strings.Join(lines, "\n"))
	}
	if raw := h.m.listLines()[0]; raw != dim.Render(hintList) {
		t.Fatalf("hint line not faint: %q", raw)
	}
}

func TestHintLineAbsent(t *testing.T) {
	// Running with the primary alone: no subagent row to point at.
	h := newHarness(t)
	h.m.running, h.m.cancel = true, func() {}
	h.m.reducer.StartTurn()
	h.m.params.Sink(event("p", "", testAgent, agent.EventRunStarted))
	h.send(tickMsg{turn: h.m.turn})
	for _, line := range viewLines(h) {
		if line == hintInput || line == hintList {
			t.Fatalf("hint without a subagent row:\n%s", strings.Join(viewLines(h), "\n"))
		}
	}

	// Idle with finished subagents and focus in the input: the list is hidden.
	idle := runningHarness(t)
	idle.m.params.Sink(event(subA, "p", "explorer", agent.EventRunFinished, took(time.Second, false)))
	idle.m.params.Sink(event(subB, "p", "reviewer", agent.EventRunFinished, took(time.Second, false)))
	idle.send(tickMsg{turn: idle.m.turn})
	idle.m.Update(turnDoneMsg{turn: idle.m.turn})
	for _, line := range viewLines(idle) {
		if line == hintInput || line == hintList {
			t.Fatalf("hint while the list is hidden:\n%s", strings.Join(viewLines(idle), "\n"))
		}
	}
}

func TestHintLineFitsNarrowWidth(t *testing.T) {
	h := runningHarness(t)
	h.send(tea.WindowSizeMsg{Width: 20, Height: 30})
	h.send(keyDownMsg)
	for _, line := range viewLines(h) {
		if w := lipgloss.Width(line); w > 20 {
			t.Fatalf("line wider than 20 (%d): %q", w, line)
		}
	}
}

func TestDetailRuleEmbedsAgentAndLabel(t *testing.T) {
	for _, tc := range []struct {
		name          string
		width         int
		agent, label  string
		want          string
		wantFillWidth int
	}{
		{"label", 40, "explorer", "scan files", "── explorer · scan files " + strings.Repeat("─", 15), 40},
		{"no label", 30, "explorer", "", "── explorer " + strings.Repeat("─", 18), 30},
		{"label cut", 24, "explorer", "scan every file in the repository", "── explorer · scan ever ", 24},
		{"narrow", 8, "explorer", "x", "── expl ", 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := plain(detailRule(tc.width, tc.agent, tc.label))
			if got != tc.want || lipgloss.Width(got) != tc.wantFillWidth {
				t.Fatalf("detail rule %q (%d wide), want %q", got, lipgloss.Width(got), tc.want)
			}
		})
	}
}

func TestDetailTailIsIndentedByListIndent(t *testing.T) {
	h := openDetail(t, 100)
	h.streamLines(2)
	lines := viewLines(h)
	i, tail := detailOf(t, lines)
	if len(tail) != 2 || tail[0] != indent+"answer line 0" || tail[1] != indent+"answer line 1" {
		t.Fatalf("tail %q after rule %q", tail, lines[i])
	}
}

// The live area at two widths, for the documentation: one running subagent, two finished,
// one selected with its detail open.
func TestAgentListExample(t *testing.T) {
	for _, width := range []int{100, 50} {
		h := newHarness(t)
		h.m.running, h.m.cancel = true, func() {}
		h.m.reducer.StartTurn()
		sink := h.m.params.Sink
		sink(event("p", "", testAgent, agent.EventRunStarted, model("sonnet")))
		sink(event("p", "", testAgent, agent.EventStreamingStarted))
		sink(event("p", "", testAgent, agent.EventUsage, tokens(7_300)))
		h.send(tickMsg{turn: h.m.turn})
		h.clock.advance(20 * time.Second)
		sink(event("a", "p", "explorer", agent.EventRunStarted, model("fast"), label("map the auth flow")))
		sink(event("a", "p", "explorer", agent.EventTextDelta, text("found the handler\nit validates tokens\n")))
		sink(event("a", "p", "explorer", agent.EventToolStarted, call("a1", "read", "internal/auth/handler.go")))
		sink(event("a", "p", "explorer", agent.EventUsage, tokens(51_900)))
		sink(event("b", "p", "reviewer", agent.EventRunStarted, model("openrouter/openai/gpt-5"), label("check error handling")))
		sink(event("b", "p", "reviewer", agent.EventUsage, tokens(12_400)))
		sink(event("b", "p", "reviewer", agent.EventRunFinished, took(9*time.Second, false)))
		sink(event("c", "p", "worker", agent.EventRunStarted, label("fix the flaky test")))
		sink(event("c", "p", "worker", agent.EventRunFinished, took(4*time.Second, true)))
		h.send(tickMsg{turn: h.m.turn})
		h.clock.advance(6 * time.Second)
		h.send(tea.WindowSizeMsg{Width: width, Height: 40})
		h.send(keyDownMsg)
		h.send(keyEnterMsg)
		lines := viewLines(h)
		for _, line := range lines {
			if w := lipgloss.Width(line); w > width {
				t.Errorf("width %d: line is %d wide: %q", width, w, line)
			}
		}
		t.Logf("width %d:\n%s", width, strings.Join(lines, "\n"))
	}
}
