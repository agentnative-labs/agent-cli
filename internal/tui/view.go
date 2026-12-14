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
	ruleTail       = 2
	ruleMinLead    = 4
	titleMaxLen    = 40
	titleEllipsis  = "…"
	inputGlyph     = "›"
	inputPromptLen = 2
	infoIndent     = "  "
	infoSep        = " · "

	hintKeys    = "enter send · ctrl+j newline · esc cancel · ctrl+c quit"
	hintRunning = "running"
	hintIdle    = "idle"
)

// promptFunc draws the glyph on the first input row and indents wrapped and later rows.
func promptFunc(info textarea.PromptInfo) string {
	if info.LineNumber == 0 {
		return inputGlyph + " "
	}
	return strings.Repeat(" ", inputPromptLen)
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
	var lines []string
	if tail := m.reducer.Tail(); tail != "" {
		lines = append(lines, lipgloss.Wrap(tail, m.width, ""))
	} else if m.running {
		if line := m.replyLine(); line != "" {
			lines = append(lines, line)
		}
	}
	lines = append(lines, rule(m.width, m.title), m.input.View(), rule(m.width, ""), m.infoLine(), m.hintLine())
	if m.running {
		lines = append(lines, "")
		lines = append(lines, m.reducer.Status(m.clock(), m.width)...)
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

// infoLine is "agent · model · ctx ..."; the meter keeps its own colour.
func (m *Model) infoLine() string {
	parts := []string{m.params.Definition.Name}
	if model := m.reducer.meter.Model; model != "" {
		parts = append(parts, model)
	}
	line := dim.Render(infoIndent + strings.Join(parts, infoSep))
	if meter, level := contextMeter(m.reducer.meter); meter != "" {
		line += dim.Render(infoSep) + meterStyles[level].Render(meter)
	}
	return fitWidth(m.width, line)
}

func (m *Model) hintLine() string {
	state := hintIdle
	if m.running {
		state = hintRunning
	}
	return fitWidth(m.width, dim.Render(infoIndent+state+columnGap+hintKeys))
}
