package tui

import (
	"fmt"
	"strconv"
	"strings"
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
	// minGap and minActivity decide when the right-aligned part is dropped instead of
	// squeezing the activity further.
	minGap      = 2
	minActivity = 8
)

// listRow is a line of the agent list; run is the id of the subagent a selectable row stands for.
type listRow struct {
	text, run string
	done      bool
	// head ends in the agent name and right is the right-aligned totals; styled picks them out of text.
	head, name, right string
}

// styled colours the agent name and fades the totals; a row cut inside either stays plain there.
func (row listRow) styled() string {
	text := row.text
	if row.name != "" && strings.HasPrefix(text, row.head) {
		text = row.head[:len(row.head)-len(row.name)] + styleAccent.Render(row.name) + text[len(row.head):]
	}
	if row.right != "" && strings.HasSuffix(text, row.right) {
		text = text[:len(text)-len(row.right)] + dim.Render(row.right)
	}
	return text
}

// Rows is the agent list: one row per run, the primary first and the subagents in start
// order, finished ones included, plus one row per tool when a run has several running.
// A width of 0 or less disables fitting.
func (r *Reducer) Rows(now time.Time, width int) []listRow {
	var out []listRow
	for _, run := range r.runs {
		if run.done {
			out = append(out, listRow{text: run.doneLine(width), run: run.id, done: true})
			continue
		}
		marker, id := markerSub, run.id
		if run.parent == "" {
			marker, id = markerPrimary, ""
		}
		right := formatTotal(now.Sub(run.start)) + rightSep + compactCount(run.tokens) + tokensLabel
		activity, elapsed := run.activity(now)
		head := marker + " " + run.agent
		out = append(out, listRow{text: runLine(width, head, activity, elapsed, right), run: id, head: head, name: run.agent, right: right})
		if len(run.tools) > 1 {
			for _, t := range run.tools {
				out = append(out, listRow{text: runLine(width, indent, t.label(), formatDuration(now.Sub(t.start)), "")})
			}
		}
	}
	return out
}

func (s *runState) doneLine(width int) string {
	marker := markerDone
	if s.failed {
		marker = markerFailed
	}
	return runLine(width, marker+" "+s.agent, finishedLabel, formatDuration(s.total), compactCount(s.tokens)+tokensLabel)
}

// activity is what the run is doing and for how long, as the agent list shows it.
func (s *runState) activity(now time.Time) (text, elapsed string) {
	switch len(s.tools) {
	case 0:
		return s.phase, formatDuration(now.Sub(s.since))
	case 1:
		return s.tools[0].label(), formatDuration(now.Sub(s.tools[0].start))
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

// runLine lays out "head  activity  elapsed" with right aligned at the end. The
// activity is truncated first; if the right part still does not fit it is dropped.
func runLine(width int, head, activity, elapsed, right string) string {
	pre, post := head+columnGap, columnGap+elapsed
	rightW := lipgloss.Width(right)
	if width > 0 {
		fixed := lipgloss.Width(pre) + lipgloss.Width(post)
		if right != "" && width-fixed-rightW-minGap < min(minActivity, lipgloss.Width(activity)) {
			right, rightW = "", 0
		}
		reserved := fixed
		if right != "" {
			reserved += rightW + minGap
		}
		activity = truncate(activity, width-reserved)
	}
	line := pre + activity + post
	switch {
	case right == "":
		return fitWidth(width, line)
	case width <= 0:
		return line + strings.Repeat(" ", minGap) + right
	}
	return line + strings.Repeat(" ", width-lipgloss.Width(line)-rightW) + right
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
