package tui

import (
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/semiherdogan/agent-cli/internal/agent"
	"github.com/semiherdogan/agent-cli/internal/llm"
	"github.com/semiherdogan/agent-cli/internal/llmtest"
)

var ansiPattern = regexp.MustCompile("\x1b\\[[0-9;:]*[A-Za-z]")

// viewLines renders the view without styling, trailing spaces trimmed.
func viewLines(h *harness) []string {
	lines := strings.Split(ansiPattern.ReplaceAllString(h.m.View().Content, ""), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " ")
	}
	return lines
}

func allRule(s string, width int) bool {
	return s == strings.Repeat(ruleGlyph, width)
}

func TestViewIdleLayout(t *testing.T) {
	h := newHarnessWith(t, Options{Meter: Meter{Model: "fast"}}, nil)
	h.send(tea.WindowSizeMsg{Width: 70, Height: 20})
	h.send(tea.PasteMsg{Content: "hi"})
	lines := viewLines(h)
	want := []string{"", "› hi", "", "  tester · fast"}
	if len(lines) != len(want) || !allRule(lines[0], 70) || !allRule(lines[2], 70) {
		t.Fatalf("view:\n%s", strings.Join(lines, "\n"))
	}
	if strings.Contains(strings.Join(lines, "\n"), "idle") {
		t.Fatal("hint line shown while idle")
	}
	for _, i := range []int{1, 3} {
		if lines[i] != want[i] {
			t.Errorf("line %d: %q, want %q", i, lines[i], want[i])
		}
	}
	if strings.ContainsAny(strings.Join(lines, ""), markerPrimary+markerSub) {
		t.Fatal("agent list shown while idle")
	}
	if h.m.View().AltScreen {
		t.Fatal("alt screen enabled")
	}

	h.m.reducer.meter.Usage = &llm.Usage{PromptTokens: 50, CompletionTokens: 10}
	h.m.reducer.meter.Window = 1000
	if got := viewLines(h)[3]; got != "  tester · fast · ctx 6% 60/1.0k" {
		t.Fatalf("info with ctx: %q", got)
	}
	if want := meterStyles[meterNormal].Render("ctx 6% 60/1.0k"); !strings.Contains(h.m.View().Content, want) {
		t.Fatal("meter lost its own style")
	}
}

func TestViewMultilineInputIndent(t *testing.T) {
	h := newHarness(t)
	h.send(tea.PasteMsg{Content: "first"})
	h.send(keyCtrlJMsg)
	h.send(tea.PasteMsg{Content: "second"})
	lines := viewLines(h)
	if lines[1] != "› first" || lines[2] != "  second" {
		t.Fatalf("input rows %q", lines[:4])
	}
}

func TestViewTitleInRule(t *testing.T) {
	long := strings.Repeat("x", 60)
	conv := &agent.Conversation{Messages: []llm.Message{{Role: llm.RoleUser, Content: "  short\ntitle "}}}
	h := newHarnessWith(t, Options{}, conv)
	h.send(tea.WindowSizeMsg{Width: 60, Height: 20})
	top := viewLines(h)[0]
	if want := " short title " + strings.Repeat(ruleGlyph, ruleTail); !strings.HasSuffix(top, want) || lipgloss.Width(top) != 60 {
		t.Fatalf("rule %q", top)
	}

	h.m.title = long
	top = viewLines(h)[0]
	if want := " " + strings.Repeat("x", titleMaxLen-1) + titleEllipsis + " " + strings.Repeat(ruleGlyph, ruleTail); !strings.HasSuffix(top, want) || lipgloss.Width(top) != 60 {
		t.Fatalf("truncated title rule %q", top)
	}
	h.send(tea.WindowSizeMsg{Width: 20, Height: 20})
	if top = viewLines(h)[0]; !allRule(top, 20) {
		t.Fatalf("title kept in a narrow rule: %q", top)
	}
}

func event(run, parent, name string, kind agent.EventKind, mod ...func(*agent.Event)) agent.Event {
	ev := agent.Event{Kind: kind, RunID: run, ParentRunID: parent, Agent: name}
	for _, f := range mod {
		f(&ev)
	}
	return ev
}

func tokens(n int) func(*agent.Event) {
	return func(e *agent.Event) { e.Usage = &llm.Usage{TotalTokens: n} }
}

func runningHarness(t *testing.T, script ...llmtest.Handler) *harness {
	t.Helper()
	h := newHarness(t, script...)
	h.m.running, h.m.cancel = true, func() {}
	h.m.reducer.StartTurn()
	sink := h.m.params.Sink
	sink(event("p", "", testAgent, agent.EventRunStarted))
	sink(event("p", "", testAgent, agent.EventStreamingStarted))
	sink(event("p", "", testAgent, agent.EventUsage, tokens(183_900)))
	// Events take the clock time of the tick that applies them.
	h.send(tickMsg{turn: h.m.turn})
	h.clock.advance(720 * time.Second)
	sink(event("a", "p", "explorer", agent.EventRunStarted))
	sink(event("a", "p", "explorer", agent.EventToolStarted, call("a1", "read", "x.go")))
	sink(event("a", "p", "explorer", agent.EventToolStarted, call("a2", "bash", "make")))
	sink(event("b", "p", "reviewer", agent.EventRunStarted))
	sink(event("b", "p", "reviewer", agent.EventReasoningDelta))
	sink(event("b", "p", "reviewer", agent.EventUsage, tokens(6_300)))
	h.send(tickMsg{turn: h.m.turn})
	h.clock.advance(6 * time.Second)
	return h
}

func TestViewRunningAgentList(t *testing.T) {
	h := runningHarness(t)
	h.send(tea.WindowSizeMsg{Width: 100, Height: 20})
	lines := viewLines(h)
	info := slices.Index(lines, "  tester · ctx 0")
	if info < 0 || lines[info+1] != "" {
		t.Fatalf("no info line followed by a blank line:\n%s", strings.Join(lines, "\n"))
	}
	if strings.Contains(strings.Join(lines, "\n"), "running  ") {
		t.Fatal("hint line shown while running")
	}
	list := lines[info+2:]
	want := []string{
		"● tester  streaming  12m06s",
		"○ explorer  2 tools  6.0s",
		"    read: x.go  6.0s",
		"    bash: make  6.0s",
		"○ reviewer  thinking  6.0s",
	}
	rights := []string{"12m 6s · 183.9k tokens", "6s · 0 tokens", "", "", "6s · 6.3k tokens"}
	if len(list) != len(want) {
		t.Fatalf("agent list:\n%s", strings.Join(list, "\n"))
	}
	for i, line := range list {
		if rights[i] != "" && lipgloss.Width(line) != 100 {
			t.Errorf("line %d is %d wide: %q", i, lipgloss.Width(line), line)
		}
		if !strings.HasPrefix(line, want[i]) || !strings.HasSuffix(line, rights[i]) {
			t.Errorf("line %d:\n got %q\nwant %q ... %q", i, line, want[i], rights[i])
		}
	}
}

func TestViewRunningNarrowDropsRightPart(t *testing.T) {
	h := runningHarness(t)
	h.send(tea.WindowSizeMsg{Width: 30, Height: 20})
	for _, line := range viewLines(h) {
		if w := lipgloss.Width(line); w > 30 {
			t.Errorf("line wider than 30 (%d): %q", w, line)
		}
		if strings.Contains(line, "tokens") {
			t.Errorf("right part kept at width 30: %q", line)
		}
	}
	if got := viewLines(h); !strings.Contains(strings.Join(got, "\n"), "○ explorer  2 tools  6.0s\n") {
		t.Fatalf("activity lost:\n%s", strings.Join(got, "\n"))
	}
}

func TestMessagesInScrollback(t *testing.T) {
	h := newHarness(t, llmtest.TextReply("ok"))
	h.submit("hello\n\nworld")
	h.until("turn end", h.idle)
	printed := plainAll(h.printed)
	i := slices.Index(printed, inputGlyph+" hello")
	if i < 1 || printed[i-1] != "" {
		t.Fatalf("printed %q", printed)
	}
	if got := printed[i : i+3]; !slices.Equal(got, []string{"› hello", "", "  world"}) {
		t.Fatalf("message lines %q", got)
	}
}

func TestRecapContinuationLines(t *testing.T) {
	conv := &agent.Conversation{Messages: []llm.Message{
		{Role: llm.RoleUser, Content: "first\n\nthird"},
		{Role: llm.RoleAssistant, Content: "answer"},
	}}
	h := newHarnessWith(t, Options{}, conv)
	want := []string{dim.Render("> first"), "", dim.Render("  third"), dim.Render("answer")}
	if !slices.Equal(h.printed, want) {
		t.Fatalf("recap %q, want %q", h.printed, want)
	}
}

func TestCompactCountAndTotals(t *testing.T) {
	for n, want := range map[int]string{
		0: "0", 999: "999", 1000: "1.0k", 6349: "6.3k", 183_900: "183.9k",
		999_999: "999.9k", 1_000_000: "1.0M", 1_250_000: "1.2M",
	} {
		if got := compactCount(n); got != want {
			t.Errorf("compactCount(%d) = %q, want %q", n, got, want)
		}
	}
	for d, want := range map[time.Duration]string{
		-time.Second: "0s", 7900 * time.Millisecond: "7s", time.Minute: "1m 0s", 726 * time.Second: "12m 6s",
	} {
		if got := formatTotal(d); got != want {
			t.Errorf("formatTotal(%s) = %q, want %q", d, got, want)
		}
	}
}
