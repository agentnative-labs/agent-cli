package tui

import (
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// activityLogMax bounds the lines kept per subagent run; it is also the cost bound of the full-screen view.
const activityLogMax = 2000

// lineBuffer collects streamed text: completed lines go out, the partial last line stays.
type lineBuffer struct{ partial strings.Builder }

// add commits every completed line to out and keeps the partial last line.
func (b *lineBuffer) add(text string, out []string) []string {
	for {
		line, rest, found := strings.Cut(text, "\n")
		b.partial.WriteString(line)
		if !found {
			return out
		}
		out = append(out, b.partial.String())
		b.partial.Reset()
		text = rest
	}
}

func (b *lineBuffer) flush(out []string) []string {
	if b.partial.Len() == 0 {
		return out
	}
	out = append(out, b.partial.String())
	b.partial.Reset()
	return out
}

// activityLog is the bounded record of what a subagent did: its finished tool lines and its
// text, both already styled. fence is the markdown state of the text being added.
type activityLog struct {
	lineBuffer
	lines []string
	fence int
	table heldRows
	// tables is the table setting at the time the run started.
	tables bool
	// version changes with every addition, so a viewer knows whether its copy is stale.
	version int
	// dropped counts the lines trimmed from the front, so a viewer can tell how far the start moved.
	dropped int
	// kind is what the last logged line belongs to, for the one blank line between tools and text.
	kind blockKind
	// group is the entry of the last line while that line may still be replaced by a counted one.
	group   toolEntry
	grouped bool
	// pending says a blank line outside a code block was held back until text follows, so the log
	// never starts, ends or doubles with one.
	pending bool
	// lastBlank says the last stored line is a blank (inside a code block), which needs no separator after it.
	lastBlank bool
}

func (l *activityLog) addText(text string) {
	l.version++
	l.render(l.add(text, nil))
}

// addTool logs a finished tool call, or counts it into the last line when that is the same call
// and nothing else was logged since.
func (l *activityLog) addTool(e toolEntry) {
	// A buffered partial line or held row is text that comes before this call, so it is logged first.
	if l.partial.Len() > 0 || len(l.table) > 0 {
		l.flushPartial()
	}
	l.pending = false
	if l.grouped && l.group.same(e) {
		l.group.count++
		l.group.dur += e.dur
		l.lines[len(l.lines)-1] = indent + l.group.render()
		l.version++
		return
	}
	l.flushPartial()
	if l.kind == blockText && !l.lastBlank {
		l.lines = append(l.lines, "")
	}
	l.group, l.grouped, l.kind, l.lastBlank = e, !e.failed, blockTools, false
	l.lines = append(l.lines, indent+e.render())
	l.trim()
}

// flushPartial ends the current text message.
func (l *activityLog) flushPartial() {
	l.version++
	l.render(l.flush(nil))
	l.flushTable()
	l.trim()
	l.fence = 0
}

func (l *activityLog) render(raw []string) {
	for _, line := range raw {
		if l.tables && l.table.hold(line, l.fence) {
			continue
		}
		l.flushTable()
		l.renderLine(line)
	}
	l.trim()
}

func (l *activityLog) renderLine(line string) {
	text, fence, show := renderMarkdown(line, l.fence)
	l.fence = fence
	if !show {
		return
	}
	verbatim := fence != 0
	blank := strings.TrimSpace(line) == ""
	if !verbatim && (blank || text == "") {
		// After tools or at the start the separator rule decides, so only text blanks are held.
		l.pending = l.kind == blockText
		return
	}
	l.addLine(text, verbatim && blank)
}

func (l *activityLog) addLine(text string, blank bool) {
	if l.kind == blockTools || (l.pending && !l.lastBlank) {
		l.lines = append(l.lines, "")
	}
	l.lines = append(l.lines, text)
	l.kind, l.grouped, l.pending, l.lastBlank = blockText, false, false, blank
}

// flushTable logs the held rows; the log has no width, so a table is always aligned.
func (l *activityLog) flushTable() {
	rows := l.table.take()
	if lines, ok := renderTable(rows); ok {
		for _, line := range lines {
			l.addLine(line, false)
		}
		return
	}
	for _, row := range rows {
		l.renderLine(row)
	}
}

// trim keeps the newest activityLogMax lines and never lets the first one be blank.
func (l *activityLog) trim() {
	n := len(l.lines) - activityLogMax
	if n <= 0 {
		return
	}
	for n < len(l.lines) && strings.TrimSpace(ansi.Strip(l.lines[n])) == "" {
		n++
	}
	l.lines = slices.Delete(l.lines, 0, n)
	l.dropped += n
}

// tail is the last n lines, with the live partial line last, and the position of its first line
// counted from the first line ever added.
func (l *activityLog) tail(n int) ([]string, int) {
	live, _, show := renderMarkdown(l.partial.String(), l.fence)
	partial := l.partial.Len() > 0 && show
	// The blank line a commit would put before text that follows tools is shown from the first character.
	if partial {
		n--
	}
	gap := partial && l.kind == blockTools && live != "" && n > 0
	if gap {
		n--
	}
	start := max(len(l.lines)-max(n, 0), 0)
	out := slices.Clone(l.lines[start:])
	if gap {
		out = append(out, "")
	}
	if partial {
		out = append(out, live)
	}
	return out, l.dropped + start
}

// Subagents lists the ids of the subagent runs of the current turn, finished ones included, in start order.
func (r *Reducer) Subagents() []string {
	var ids []string
	for _, run := range r.runs {
		if run.parent != "" {
			ids = append(ids, run.id)
		}
	}
	return ids
}
