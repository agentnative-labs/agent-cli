package tui

import (
	"strings"

	"charm.land/lipgloss/v2"
)

// tailMaxRows bounds the live tail so a very long unfinished line cannot fill the screen.
const tailMaxRows = 6

var (
	replyPrefix = styleAccent.Render(markerPrimary) + " "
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
}

// commitText renders completed raw lines of the primary's text into out.
func (r *Reducer) commitText(raw, out []string) []string {
	m := &r.msg
	for _, line := range raw {
		text, fence, show := renderMarkdown(line, m.fence)
		m.fence = fence
		inBlock := show && fence != 0
		switch {
		case !show:
			m.blankRun = false
		case strings.TrimSpace(line) == "":
			if m.started && (inBlock || !m.blankRun) {
				m.blanks++
			}
			m.blankRun = !inBlock
		default:
			m.blankRun = false
			out = r.commitLine(text, inBlock, out)
		}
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
	out = r.commitText(r.tail.flush(nil), out)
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

// TailView is the unfinished line as it will look once committed, wrapped to width and
// cut to its last tailMaxRows rows.
func (r *Reducer) TailView(width int) string {
	raw := r.tail.partial.String()
	text, _, show := renderMarkdown(raw, r.msg.fence)
	if !show || strings.TrimSpace(raw) == "" {
		return ""
	}
	prefix := replyIndent
	if !r.msg.started {
		prefix = replyPrefix
	}
	rows := wrapRows(prefix, text, width)
	return strings.Join(rows[max(len(rows)-tailMaxRows, 0):], "\n")
}

// userLines is a message the user sent: accent glyph, bold text, later lines aligned under the first.
func userLines(text string) []string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if line != "" {
			lines[i] = styleBold.Render(line)
		}
	}
	return prefixLines(styleAccent.Render(inputGlyph)+" ", lines)
}
