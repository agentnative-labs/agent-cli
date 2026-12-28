package tui

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// tailMaxRows bounds the live tail so a very long unfinished line cannot fill the screen.
const tailMaxRows = 6

// tabWidth is the tab stop distance, in cells, of a user message shown in scrollback.
const tabWidth = 4

var (
	// minBlockWidth is the narrowest terminal where a user message row, the prompt and one cell of text, fits.
	minBlockWidth = promptWidth + 2

	replyPrefix = styleMarker.Render(markerPrimary) + " "
	replyIndent = strings.Repeat(" ", lipgloss.Width(replyPrefix))
)

// blockKind is what the last committed line of the turn belonged to, for the spacing rule.
type blockKind int

const (
	blockNone blockKind = iota
	blockText
	blockTools
)

// message is the state of the primary's text message being committed.
type message struct {
	// fence is the backtick count of the open fenced block, 0 outside one.
	fence   int
	started bool
	// blankRun says the last line was a blank outside a fenced block, so a run of them commits once.
	blankRun bool
	// blanks are blank lines held back until text follows, so a message never ends or starts with one.
	blanks int
	table  heldRows
}

// commitText renders completed raw lines of the primary's text into out, holding table rows
// until a line that is not one, or the end of the message.
func (r *Reducer) commitText(raw, out []string) []string {
	for _, line := range raw {
		if r.tables && r.msg.table.hold(line, r.msg.fence) {
			continue
		}
		out = r.commitMarkdown(line, r.flushTable(out))
	}
	return out
}

func (r *Reducer) commitMarkdown(line string, out []string) []string {
	m := &r.msg
	text, fence, show := renderMarkdown(line, m.fence)
	m.fence = fence
	inBlock := show && fence != 0
	switch {
	case !show:
		m.blankRun = false
	case strings.TrimSpace(line) == "" || text == "":
		if m.started && (inBlock || !m.blankRun) {
			m.blanks++
		}
		m.blankRun = !inBlock
	default:
		m.blankRun = false
		out = r.commitLine(text, inBlock, out)
	}
	return out
}

// flushTable commits the held rows: aligned when they are a table that fits the terminal,
// otherwise line by line like any other text.
func (r *Reducer) flushTable(out []string) []string {
	rows := r.msg.table.take()
	if len(rows) == 0 {
		return out
	}
	lines, ok := renderTable(rows)
	if !ok || (r.width > 0 && lipgloss.Width(replyPrefix)+ansi.StringWidthWc(lines[0]) > r.width) {
		for _, row := range rows {
			out = r.commitMarkdown(row, out)
		}
		return out
	}
	r.msg.blankRun = false
	for _, line := range lines {
		out = r.commitLine(line, true, out)
	}
	return out
}

// commitLine appends one text line with the blank lines held before it. A line inside a
// fenced block stays verbatim so it can be copied; the others wrap like the live tail.
func (r *Reducer) commitLine(text string, verbatim bool, out []string) []string {
	m := &r.msg
	prefix := replyIndent
	if !m.started {
		if r.last == blockTools {
			out = append(out, "")
		}
		prefix, m.started, r.last = replyPrefix, true, blockText
	}
	for ; m.blanks > 0; m.blanks-- {
		out = append(out, "")
	}
	if verbatim {
		return append(out, prefix+text)
	}
	return append(out, wrapRows(prefix, text, r.width)...)
}

// wrapRows wraps text to width, the prefix on the first row and an aligned indent on the
// others. A width of 0 or less, as before the first window size, leaves the text unwrapped.
func wrapRows(prefix, text string, width int) []string {
	if width <= 0 {
		return []string{prefix + text}
	}
	rows := strings.Split(lipgloss.Wrap(text, max(width-lipgloss.Width(prefix), 1), ""), "\n")
	return prefixLines(prefix, rows)
}

// endMessage commits the unfinished line and closes the message, dropping its fence state.
func (r *Reducer) endMessage(out []string) []string {
	out = r.flushTable(r.commitText(r.tail.flush(nil), out))
	r.msg = message{}
	return out
}

// blockLine commits a tool or finish line, with one blank line after text.
func (r *Reducer) blockLine(line string, out []string) []string {
	if r.last == blockText {
		out = append(out, "")
	}
	r.last = blockTools
	return append(out, line)
}

// TailView is a counter of the held table rows, if any, above the unfinished line.
func (r *Reducer) TailView(width int) string {
	line := r.unfinishedView(width)
	n := len(r.msg.table)
	if n == 0 {
		return line
	}
	held := replyIndent + dim.Render(fmt.Sprintf(tableTailFormat, n))
	if line == "" {
		return held
	}
	return held + "\n" + line
}

// unfinishedView is the unfinished line as it will look once committed, wrapped to width and
// cut to its last tailMaxRows rows.
func (r *Reducer) unfinishedView(width int) string {
	raw := r.tail.partial.String()
	text, _, show := renderMarkdown(raw, r.msg.fence)
	if !show || strings.TrimSpace(raw) == "" || text == "" {
		return ""
	}
	prefix := replyIndent
	if !r.msg.started {
		prefix = replyPrefix
	}
	rows := wrapRows(prefix, text, width)
	return strings.Join(rows[max(len(rows)-tailMaxRows, 0):], "\n")
}

// expandTabs turns each tab into spaces up to the next tab stop, counted in display cells from
// the start of the line, because the width functions count a tab as no cell at all.
func expandTabs(line string) string {
	if !strings.Contains(line, "\t") {
		return line
	}
	var b strings.Builder
	col := 0
	for _, c := range line {
		if c == '\t' {
			n := tabWidth - col%tabWidth
			b.WriteString(strings.Repeat(" ", n))
			col += n
			continue
		}
		b.WriteRune(c)
		col += lipgloss.Width(string(c))
	}
	return b.String()
}

// userLines is a message the user sent: bold glyph and text on a background block, later lines
// aligned under the first. With a known width every row is wrapped, and with colour padded to it.
// Without colour, or at a width where a block row cannot fit, the rows are bold text only, and
// below that width the terminal does the wrapping.
func (r *Reducer) userLines(text string) []string {
	wrap := r.width >= minBlockWidth
	block := wrap && !r.noColor
	var rows []string
	for _, line := range strings.Split(text, "\n") {
		line = expandTabs(line)
		if !wrap {
			rows = append(rows, line)
			continue
		}
		rows = append(rows, strings.Split(lipgloss.Wrap(line, r.width-promptWidth, ""), "\n")...)
	}
	rows = prefixLines(promptPrefix, rows)
	style := styleBold
	if block {
		bg := userBgDark
		if r.lightBg {
			bg = userBgLight
		}
		style = style.Background(bg)
	}
	for i, row := range rows {
		if block {
			row += strings.Repeat(" ", max(r.width-lipgloss.Width(row), 0))
		}
		if row != "" {
			rows[i] = style.Render(row)
		}
	}
	return rows
}
