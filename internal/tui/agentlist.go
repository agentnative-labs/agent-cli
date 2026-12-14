package tui

import (
	"fmt"
	"strconv"
	"time"

	"charm.land/lipgloss/v2"
)

const (
	columnGap     = "  "
	markerPrimary = "●"
	markerSub     = "○"
	markerDone    = "✓"
	markerFailed  = "✗"
	rightSep      = " · "
	tokensLabel   = " tokens"
	// minGap separates the left part of a row from the right-aligned totals.
	minGap = 2
	// minActivity and minLabel are the narrowest a truncated activity or label may get;
	// below that the part is dropped instead.
	minActivity = 8
	minLabel    = 8
)

// listRow is a line of the agent list; run is the id of the subagent a selectable row stands for.
type listRow struct {
	run  string
	done bool
	segs []segment
}

// Rows is the agent list: one row per run, the primary first and the subagents in start
// order, finished ones included, plus one row per tool when a run has several running.
// width is what the row may use, the selection gutter excluded; 0 or less disables fitting.
func (r *Reducer) Rows(now time.Time, width int) []listRow {
	var out []listRow
	for _, run := range r.runs {
		id := run.id
		if run.parent == "" {
			id = ""
		}
		out = append(out, listRow{run: id, done: run.done, segs: run.parts(now).fit(width).segments(width, run.done)})
		if len(run.tools) > 1 {
			for _, t := range run.tools {
				out = append(out, listRow{segs: clip([]segment{{text: indent + t.activity() + columnGap + formatDuration(now.Sub(t.start))}}, width)})
			}
		}
	}
	return out
}

// parts is the content of the run's row before it is fitted to a width.
func (s *runState) parts(now time.Time) rowParts {
	p := rowParts{marker: markerSub, name: s.agent, model: s.model, label: s.label}
	switch {
	case s.done && s.failed:
		p.marker, p.right = markerFailed, rowTotals(s.total, s.tokens)
	case s.done:
		p.marker, p.right = markerDone, rowTotals(s.total, s.tokens)
	default:
		if s.parent == "" {
			p.marker = markerPrimary
		}
		p.activity, p.elapsed = s.activity(now)
		p.right = rowTotals(now.Sub(s.start), s.tokens)
	}
	return p
}

func rowTotals(total time.Duration, tokens int) string {
	return formatTotal(total) + rightSep + compactCount(tokens)
}

// activity is what the run is doing and for how long, as the agent list shows it.
func (s *runState) activity(now time.Time) (text, elapsed string) {
	switch len(s.tools) {
	case 0:
		return s.phase, formatDuration(now.Sub(s.since))
	case 1:
		return s.tools[0].activity(), formatDuration(now.Sub(s.tools[0].start))
	}
	return strconv.Itoa(len(s.tools)) + toolsUnit, formatDuration(now.Sub(s.since))
}

// PrimaryActivity is the primary agent's activity; before its first event it is waiting since the
// turn start. ok is false once the primary has finished, as nothing is left to wait for.
func (r *Reducer) PrimaryActivity(now time.Time) (text, elapsed string, ok bool) {
	for _, run := range r.runs {
		if run.parent == "" {
			text, elapsed = run.activity(now)
			return text, elapsed, true
		}
	}
	if r.primaryDone {
		return "", "", false
	}
	return phaseWaiting, formatDuration(now.Sub(r.turnStart)), true
}

func truncate(s string, width int) string {
	if width <= 0 {
		return ""
	}
	return lipgloss.NewStyle().MaxWidth(width).Render(s)
}

func fitWidth(width int, s string) string {
	if width <= 0 {
		return s
	}
	return truncate(s, width)
}

// formatTotal is the elapsed time of a whole run, such as 12m 6s.
func formatTotal(d time.Duration) string {
	d = max(d, 0)
	if d < time.Minute {
		return fmt.Sprintf("%ds", int64(d/time.Second))
	}
	return fmt.Sprintf("%dm %ds", int64(d/time.Minute), int64(d%time.Minute/time.Second))
}
