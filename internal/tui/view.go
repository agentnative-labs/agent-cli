package tui

import (
	"strings"

	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

const (
	ruleGlyph = "─"
	// ruleTail is the stretch of rule kept to the right of an embedded title.
	ruleTail      = 2
	ruleMinLead   = 4
	titleMaxLen   = 40
	titleEllipsis = "…"
	// promptGlyph marks user messages, the input prompt and the selected agent row.
	promptGlyph = "❯"
	infoIndent  = "  "
)

// Derived from the display width, so a wider glyph keeps every alignment correct.
var (
	promptPrefix = promptGlyph + " "
	promptWidth  = lipgloss.Width(promptPrefix)
	promptIndent = strings.Repeat(" ", promptWidth)
)

// promptFunc draws the glyph on the first input row and indents wrapped and later rows.
func promptFunc(info textarea.PromptInfo) string {
	if info.LineNumber == 0 {
		return promptPrefix
	}
	return promptIndent
}

// rule is a dim horizontal line across the width, with the title embedded near the
// right end when it fits.
func rule(width int, title string) string {
	width = max(width, 0)
	label := ""
	if title != "" {
		if r := []rune(title); len(r) > titleMaxLen {
			title = string(r[:titleMaxLen-1]) + titleEllipsis
		}
		label = " " + title + " "
	}
	tail := ruleTail
	if lipgloss.Width(label)+tail+ruleMinLead > width {
		label, tail = "", 0
	}
	lead := width - lipgloss.Width(label) - tail
	return dim.Render(strings.Repeat(ruleGlyph, lead) + label + strings.Repeat(ruleGlyph, tail))
}

func (m *Model) View() tea.View {
	if v, ok := m.fullScreen(); ok {
		return v
	}
	var lines []string
	if tail := m.reducer.TailView(m.reducer.width); tail != "" {
		lines = append(lines, tail)
	} else if m.running {
		if line := m.replyLine(); line != "" {
			lines = append(lines, line)
		}
	}
	lines = append(lines, rule(m.width, m.title), m.input.View(), rule(m.width, ""))
	lines = append(append(append(lines, m.menuLines()...), m.queueLines()...), m.infoLine())
	if m.listVisible() {
		lines = append(lines, "")
		lines = append(lines, m.listLines()...)
	}
	return tea.NewView(strings.Join(lines, "\n"))
}

// spinnerSet only supplies frames; the model's own tick and frame counter drive them.
var spinnerSet = spinner.MiniDot

func spinnerFrame(i int) string {
	return spinnerSet.Frames[i%len(spinnerSet.Frames)]
}

// replyLine marks where the reply will appear: spinner, the primary's activity and its elapsed time.
// It is empty when the primary has nothing left to do.
func (m *Model) replyLine() string {
	activity, elapsed, ok := m.reducer.PrimaryActivity(m.clock())
	if !ok {
		return ""
	}
	return fitWidth(m.width, dim.Render(spinnerFrame(m.frame)+" "+activity+columnGap+elapsed))
}

// infoLine is "agent · model · profile · ctx ..." with the plan usage right aligned.
func (m *Model) infoLine() string {
	parts := []string{m.params.Definition.Name}
	if model := m.reducer.meter.Model; model != "" {
		parts = append(parts, model)
	}
	if profile := m.reducer.meter.Profile; profile != "" {
		parts = append(parts, profile)
	}
	line := dim.Render(infoIndent + strings.Join(parts, separator))
	if meter, level := contextMeter(m.reducer.meter); meter != "" {
		line += dim.Render(separator) + meterStyles[level].Render(meter)
	}
	// Plan usage goes first on a narrow terminal: it is left out rather than cut.
	if plan := planUsage(m.reducer.plan.windows, m.clock()); plan != "" {
		// The right margin mirrors the left indent; an unknown width has no right edge.
		pad := minGap
		if m.width > 0 {
			pad = m.width - len(infoIndent) - lipgloss.Width(line) - lipgloss.Width(plan)
		}
		if pad >= minGap {
			line += strings.Repeat(" ", pad) + plan
		}
	}
	return fitWidth(m.width, line)
}
