package tui

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/llm"
)

const (
	fiveHours = 300
	sevenDays = 10080
)

func TestWindowLabel(t *testing.T) {
	for minutes, want := range map[int]string{fiveHours: "5h", sevenDays: "7d", 30: "30m", 90: "1h", 2880: "2d"} {
		if got := windowLabel(minutes); got != want {
			t.Errorf("windowLabel(%d) = %q, want %q", minutes, got, want)
		}
	}
}

func TestRemaining(t *testing.T) {
	cases := map[time.Duration]string{
		-time.Second:                     "now",
		0:                                "now",
		30 * time.Second:                 "1m",
		59 * time.Minute:                 "59m",
		time.Hour:                        "1h",
		80 * time.Minute:                 "1h 20m",
		2 * time.Hour:                    "2h",
		3 * 24 * time.Hour:               "3d",
		(3*24+4)*time.Hour + time.Minute: "3d 4h",
	}
	for d, want := range cases {
		if got := remaining(d); got != want {
			t.Errorf("remaining(%s) = %q, want %q", d, got, want)
		}
	}
	if got := remaining(math.MaxInt64); !strings.HasPrefix(got, "106751d") {
		t.Errorf("remaining(max) = %q", got)
	}
}

func TestPlanUsageRender(t *testing.T) {
	now := newFakeClock().Now()
	at := func(d time.Duration) time.Time { return now.Add(d) }
	cases := []struct {
		name    string
		windows []llm.PlanWindow
		want    string
	}{
		{"empty", nil, ""},
		{"both", []llm.PlanWindow{{Minutes: fiveHours, UsedPercent: 41.6, ResetsAt: at(80 * time.Minute)}, {Minutes: sevenDays, UsedPercent: 18.4, ResetsAt: at(76 * time.Hour)}}, "5h 42% 1h 20m   7d 18% 3d 4h"},
		{"unknown reset", []llm.PlanWindow{{Minutes: fiveHours, UsedPercent: 5}}, "5h 5%"},
		{"expired dropped", []llm.PlanWindow{{Minutes: fiveHours, UsedPercent: 99, ResetsAt: at(-time.Minute)}, {Minutes: sevenDays, UsedPercent: 1, ResetsAt: at(time.Hour)}}, "7d 1% 1h"},
		{"clamped", []llm.PlanWindow{{Minutes: fiveHours, UsedPercent: 120}, {Minutes: sevenDays, UsedPercent: -3}}, "5h 100%   7d 0%"},
		{"huge", []llm.PlanWindow{{Minutes: fiveHours, UsedPercent: 1e300}, {Minutes: sevenDays, UsedPercent: -1e300}}, "5h 100%   7d 0%"},
	}
	for _, tc := range cases {
		if got := ansiPattern.ReplaceAllString(planUsage(tc.windows, now), ""); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestPlanUsageColours(t *testing.T) {
	if meterStyles[meterNormal].Render("x") == meterStyles[meterWarn].Render("x") {
		t.Fatal("styles render alike; the check below would prove nothing")
	}
	now := newFakeClock().Now()
	for pct, level := range map[int]meterLevel{69: meterNormal, 70: meterWarn, 89: meterWarn, 90: meterCritical} {
		got := planUsage([]llm.PlanWindow{{Minutes: fiveHours, UsedPercent: float64(pct), ResetsAt: now.Add(time.Hour)}}, now)
		usage := fmt.Sprintf("5h %d%%", pct)
		want := meterStyles[level].Render(usage + " 1h")
		if level == meterNormal {
			want = usage + dim.Render(" 1h")
		}
		if got != want {
			t.Errorf("%d%%: %q, want %q", pct, got, want)
		}
	}
}

func planEvent(provider string, windows ...llm.PlanWindow) func(*agent.Event) {
	return func(e *agent.Event) { e.Provider, e.Windows = provider, windows }
}

func provider(name string) func(*agent.Event) { return func(e *agent.Event) { e.Provider = name } }

func TestReducerPlanUsageMergeAndProvider(t *testing.T) {
	s := newScript(t)
	s.emit(runP, agent.EventRunStarted, provider("clau\x1bde"))
	if s.r.meter.Provider != "claude" {
		t.Fatalf("provider %q not sanitised", s.r.meter.Provider)
	}
	s.emit(runP, agent.EventPlanUsage, planEvent("claude", llm.PlanWindow{Minutes: fiveHours, UsedPercent: 10}, llm.PlanWindow{Minutes: sevenDays, UsedPercent: 20}))
	// A subagent on the same plan updates it; one on another provider does not.
	s.emit(runA, agent.EventPlanUsage, planEvent("cla\x07ude", llm.PlanWindow{Minutes: sevenDays, UsedPercent: 30}))
	s.emit(runB, agent.EventPlanUsage, planEvent("openai", llm.PlanWindow{Minutes: fiveHours, UsedPercent: 90}))
	if got := planUsage(s.r.plan.windows, time.Time{}); ansiPattern.ReplaceAllString(got, "") != "5h 10%   7d 30%" {
		t.Fatalf("plan usage %q", got)
	}
	if len(s.lines) != 0 {
		t.Fatalf("plan usage printed %q", s.lines)
	}
	s.emit(runP, agent.EventRunStarted, provider("claude"))
	if len(s.r.plan.windows) != 2 {
		t.Fatal("same provider cleared the windows")
	}
	s.emit(runP, agent.EventRunStarted, provider("openai"))
	if len(s.r.plan.windows) != 0 {
		t.Fatal("a provider change kept the windows")
	}
}

func TestInfoLinePlanUsage(t *testing.T) {
	h := newHarnessWith(t, Options{Meter: Meter{Model: "fake/model-x", Provider: "fake"}}, nil)
	h.send(tea.WindowSizeMsg{Width: 80, Height: 20})
	resets := h.clock.Now().Add(80 * time.Minute)
	h.m.reducer.Apply(agent.Event{Kind: agent.EventPlanUsage, Provider: "fake", Windows: []llm.PlanWindow{
		{Minutes: fiveHours, UsedPercent: 42, ResetsAt: resets},
		{Minutes: sevenDays, UsedPercent: 22},
	}}, nil)
	const left, block = "  tester · fake/model-x", "5h 42% 1h 20m   7d 22%"
	if got, want := viewLines(h)[3], planLine(80, left, block); got != want {
		t.Fatalf("info line %q, want %q", got, want)
	}
	fits := lipgloss.Width(left) + minGap + lipgloss.Width(block) + len(infoIndent)
	h.send(tea.WindowSizeMsg{Width: fits, Height: 20})
	if got, want := viewLines(h)[3], planLine(fits, left, block); got != want {
		t.Fatalf("tight info line %q, want %q", got, want)
	}
	h.send(tea.WindowSizeMsg{Width: fits - 1, Height: 20})
	if got := viewLines(h)[3]; got != left {
		t.Fatalf("narrow info line %q", got)
	}
	h.m.reducer.plan.windows = h.m.reducer.plan.windows[:1]
	h.clock.advance(81 * time.Minute)
	h.send(tea.WindowSizeMsg{Width: 80, Height: 20})
	if got := viewLines(h)[3]; got != "  tester · fake/model-x" {
		t.Fatalf("expired window shown: %q", got)
	}
}

func TestInfoLinePlanUsageUnknownWidth(t *testing.T) {
	h := newHarnessWith(t, Options{Meter: Meter{Model: "fake/model-x", Provider: "fake"}}, nil)
	h.m.reducer.plan.merge([]llm.PlanWindow{
		{Minutes: fiveHours, UsedPercent: 42},
		{Minutes: sevenDays, UsedPercent: 22},
	})
	// The model starts at defaultWidth and ignores a 0x0 size, so only a test can unset it.
	h.m.width = 0
	want := "  tester · fake/model-x" + strings.Repeat(" ", minGap) + "5h 42%   7d 22%"
	if got := ansiPattern.ReplaceAllString(h.m.infoLine(), ""); got != want {
		t.Fatalf("info line %q, want %q", got, want)
	}
}

func TestInfoLinePlanUsageWideCharacters(t *testing.T) {
	h := newHarnessWith(t, Options{Meter: Meter{Model: "fake/model-x", Profile: "設計", Provider: "fake"}}, nil)
	h.m.reducer.plan.merge([]llm.PlanWindow{{Minutes: fiveHours, UsedPercent: 42}})
	const left, block = "  tester · fake/model-x · 設計", "5h 42%"
	fits := lipgloss.Width(left) + minGap + lipgloss.Width(block) + len(infoIndent)
	for _, width := range []int{80, fits} {
		h.send(tea.WindowSizeMsg{Width: width, Height: 20})
		if got := lipgloss.Width(h.m.infoLine()); got != width-len(infoIndent) {
			t.Fatalf("width %d: line is %d cells", width, got)
		}
		if got, want := viewLines(h)[3], planLine(width, left, block); got != want {
			t.Fatalf("width %d: info line %q, want %q", width, got, want)
		}
	}
	h.send(tea.WindowSizeMsg{Width: fits - 1, Height: 20})
	if got := viewLines(h)[3]; got != left {
		t.Fatalf("narrow info line %q", got)
	}
}

// planLine is the info line with block right aligned.
func planLine(width int, left, block string) string {
	return left + strings.Repeat(" ", width-len(infoIndent)-lipgloss.Width(left)-lipgloss.Width(block)) + block
}

// planHarness is an idle, sized chat with one stored window that resets in 80 minutes.
func planHarness(t *testing.T) *harness {
	t.Helper()
	h := newHarnessWith(t, Options{Meter: Meter{Model: "fake/model-x", Provider: "fake"}}, nil)
	h.send(tea.WindowSizeMsg{Width: 80, Height: 20})
	h.m.reducer.plan.merge([]llm.PlanWindow{{Minutes: fiveHours, UsedPercent: 42, ResetsAt: h.clock.Now().Add(80 * time.Minute)}})
	return h
}

func TestIdlePlanTickHidesExpiredWindow(t *testing.T) {
	h := planHarness(t)
	h.clock.advance(20 * time.Minute)
	if _, cmd := h.m.Update(planTickMsg{}); cmd == nil {
		t.Fatal("no next tick while a window is stored")
	}
	if got := viewLines(h)[3]; got != planLine(80, "  tester · fake/model-x", "5h 42% 1h") {
		t.Fatalf("info line %q", got)
	}
	h.clock.advance(61 * time.Minute)
	h.m.Update(planTickMsg{})
	if got := viewLines(h)[3]; got != "  tester · fake/model-x" {
		t.Fatalf("expired window shown: %q", got)
	}
}

func TestPlanTickArming(t *testing.T) {
	h := planHarness(t)
	windows := h.m.reducer.plan
	h.m.reducer.plan = planMeter{}
	if cmd := h.m.planTick(printedMsg{}); cmd != nil {
		t.Fatal("tick armed with no windows")
	}
	if _, cmd := h.m.Update(planTickMsg{}); cmd != nil || h.m.planTicking {
		t.Fatal("tick re-armed with no windows")
	}
	h.m.reducer.plan.merge([]llm.PlanWindow{
		{Minutes: fiveHours, UsedPercent: 1, ResetsAt: h.clock.Now()},
		{Minutes: sevenDays, UsedPercent: 1},
	})
	if cmd := h.m.planTick(printedMsg{}); cmd != nil {
		t.Fatal("tick armed with only expired and unknown resets")
	}
	h.m.reducer.plan = windows
	h.m.running = true
	if cmd := h.m.planTick(printedMsg{}); cmd != nil {
		t.Fatal("tick armed during a turn")
	}
	h.m.running = false
	if cmd := h.m.planTick(printedMsg{}); cmd == nil {
		t.Fatal("tick not armed when idle with a window")
	}
	if cmd := h.m.planTick(printedMsg{}); cmd != nil {
		t.Fatal("second tick armed while one is pending")
	}
	// A tick that arrives during a turn ends there; the end of the turn arms the next one.
	h.m.running = true
	if cmd := h.m.planTick(planTickMsg{}); cmd != nil || h.m.planTicking {
		t.Fatal("tick re-armed during a turn")
	}
	h.m.running = false
	if cmd := h.m.planTick(turnDoneMsg{}); cmd == nil {
		t.Fatal("tick not armed at the end of a turn")
	}
}

func TestClearKeepsPlanUsage(t *testing.T) {
	h := planHarness(t)
	h.submit(commandClear)
	h.wantPrinted(clearedNotice)
	if got := viewLines(h)[3]; got != planLine(80, "  tester · fake/model-x", "5h 42% 1h 20m") {
		t.Fatalf("info line after /clear %q", got)
	}
}

func TestAgentSwitchClearsOtherProvidersPlan(t *testing.T) {
	h := newHarness(t)
	h.m.reducer.showProvider("claude")
	h.m.reducer.plan.merge([]llm.PlanWindow{{Minutes: fiveHours, UsedPercent: 1}})
	h.m.meterModel(h.m.params.Config, h.m.params.Definition)
	if h.m.reducer.meter.Provider != "fake" || len(h.m.reducer.plan.windows) != 0 {
		t.Fatalf("provider %q, windows %+v", h.m.reducer.meter.Provider, h.m.reducer.plan.windows)
	}
}
