package tui

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/llm"
)

const (
	minutesPerHour = 60
	minutesPerDay  = 24 * minutesPerHour
	// remainingNow is the time left of a window whose reset has come.
	remainingNow = "now"
	unitMinute   = "m"
	unitHour     = "h"
	unitDay      = "d"
	unitFormat   = "%d%s"
	// maxRemaining leaves room for remaining to round up without overflowing.
	maxRemaining = math.MaxInt64 - time.Minute
	// planTickInterval is how often an idle chat redraws the time left; it is shown in minutes.
	planTickInterval = 30 * time.Second
	// planGap separates the usage windows.
	planGap = "   "
)

// planTickMsg only causes a redraw: View reads the clock.
type planTickMsg struct{}

// planTick runs after every message and keeps one redraw pending while an idle chat has a
// reset still ahead. A running turn redraws by itself; its end arms the tick again.
func (m *Model) planTick(msg tea.Msg) tea.Cmd {
	if _, ok := msg.(planTickMsg); ok {
		m.planTicking = false
	}
	if m.running || m.planTicking || !m.reducer.plan.counting(m.clock()) {
		return nil
	}
	m.planTicking = true
	return tea.Tick(planTickInterval, func(time.Time) tea.Msg { return planTickMsg{} })
}

// planMeter holds the latest plan usage windows of the shown model's provider, one per
// window length, shortest first. It is never stored in a session.
type planMeter struct {
	windows []llm.PlanWindow
}

// counting reports whether a window has a known reset after now, the only thing a redraw
// can change.
func (p *planMeter) counting(now time.Time) bool {
	return slices.ContainsFunc(p.windows, func(w llm.PlanWindow) bool { return w.ResetsAt.After(now) })
}

// merge replaces the windows of the lengths ws carries and keeps the others, since a
// report may name only one window.
func (p *planMeter) merge(ws []llm.PlanWindow) {
	for _, w := range ws {
		i := slices.IndexFunc(p.windows, func(o llm.PlanWindow) bool { return o.Minutes == w.Minutes })
		if i < 0 {
			p.windows = append(p.windows, w)
		} else {
			p.windows[i] = w
		}
	}
	slices.SortFunc(p.windows, func(a, b llm.PlanWindow) int { return a.Minutes - b.Minutes })
}

// planEvent applies a plan_usage event and reports whether ev was one. Another provider's
// report (a subagent on another plan) leaves the footer alone.
func (r *Reducer) planEvent(ev agent.Event) bool {
	if ev.Kind != agent.EventPlanUsage {
		return false
	}
	if p := sanitize(ev.Provider); p != "" && p == r.meter.Provider {
		r.plan.merge(ev.Windows)
	}
	return true
}

// showProvider sets the provider of the shown model; the windows of another provider are dropped.
func (r *Reducer) showProvider(provider string) {
	if provider != r.meter.Provider {
		r.meter.Provider, r.plan = provider, planMeter{}
	}
}

// meterRun shows the model of the primary's run_started event.
func (r *Reducer) meterRun(ev agent.Event) {
	r.meter.Model, r.meter.Window, r.meter.Profile = ev.Model, ev.ContextWindow, ev.Profile
	r.showProvider(sanitize(ev.Provider))
}

// planUsage renders the windows as "5h 42% 1h 20m   7d 18% 3d 4h"; a window whose reset
// has passed shows stale numbers and is left out until the next report.
func planUsage(windows []llm.PlanWindow, now time.Time) string {
	var parts []string
	for _, w := range windows {
		known := !w.ResetsAt.IsZero()
		if known && !w.ResetsAt.After(now) {
			continue
		}
		// Clamped first: converting a float outside the int range is undefined.
		pct := int(math.Round(min(max(w.UsedPercent, 0), percentMax)))
		text := fmt.Sprintf("%s %d%%", windowLabel(w.Minutes), pct)
		left := ""
		if known {
			left = " " + remaining(w.ResetsAt.Sub(now))
		}
		parts = append(parts, planWindowText(percentLevel(pct), text, left))
	}
	return strings.Join(parts, planGap)
}

// planWindowText colours one window. Nothing is fainter than the normal level, so there the
// usage is plain to stand out from the time left; an alarm colour covers both as one unit.
func planWindowText(level meterLevel, usage, left string) string {
	if level != meterNormal {
		return meterStyles[level].Render(usage + left)
	}
	if left != "" {
		left = meterStyles[level].Render(left)
	}
	return literal.Render(usage) + left
}

func percentLevel(pct int) meterLevel {
	switch {
	case pct >= meterCriticalPercent:
		return meterCritical
	case pct >= meterWarnPercent:
		return meterWarn
	}
	return meterNormal
}

// windowLabel names a window by its length: 300 minutes is 5h, 10080 is 7d.
func windowLabel(minutes int) string {
	switch {
	case minutes < minutesPerHour:
		return fmt.Sprintf(unitFormat, minutes, unitMinute)
	case minutes < minutesPerDay:
		return fmt.Sprintf(unitFormat, minutes/minutesPerHour, unitHour)
	}
	return fmt.Sprintf(unitFormat, minutes/minutesPerDay, unitDay)
}

// remaining rounds up to whole minutes, so a window never shows 0m before its reset.
func remaining(d time.Duration) string {
	if d <= 0 {
		return remainingNow
	}
	mins := int((min(d, maxRemaining) + time.Minute - 1) / time.Minute)
	switch {
	case mins < minutesPerHour:
		return fmt.Sprintf(unitFormat, mins, unitMinute)
	case mins < minutesPerDay:
		return withSecondUnit(mins/minutesPerHour, unitHour, mins%minutesPerHour, unitMinute)
	}
	return withSecondUnit(mins/minutesPerDay, unitDay, mins%minutesPerDay/minutesPerHour, unitHour)
}

// withSecondUnit drops a zero second unit: 3d, not 3d 0h.
func withSecondUnit(major int, majorUnit string, minor int, minorUnit string) string {
	out := fmt.Sprintf(unitFormat, major, majorUnit)
	if minor != 0 {
		out += " " + fmt.Sprintf(unitFormat, minor, minorUnit)
	}
	return out
}
