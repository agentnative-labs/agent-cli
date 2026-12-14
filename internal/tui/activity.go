package tui

import (
	"slices"
	"strings"
)

// activityLogMax bounds the lines kept per subagent run.
const activityLogMax = 200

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
}

func (l *activityLog) addText(text string) {
	l.render(l.add(text, nil))
}

func (l *activityLog) addLine(line string) {
	l.flushPartial()
	l.lines = append(l.lines, line)
	l.trim()
}

// flushPartial ends the current text message.
func (l *activityLog) flushPartial() {
	l.render(l.flush(nil))
	l.fence = 0
}

func (l *activityLog) render(raw []string) {
	for _, line := range raw {
		text, fence, show := renderMarkdown(line, l.fence)
		l.fence = fence
		if show {
			l.lines = append(l.lines, text)
		}
	}
	l.trim()
}

func (l *activityLog) trim() {
	if n := len(l.lines) - activityLogMax; n > 0 {
		l.lines = slices.Delete(l.lines, 0, n)
	}
}

// tail is the last n lines, with the live partial line last.
func (l *activityLog) tail(n int) []string {
	live, _, show := renderMarkdown(l.partial.String(), l.fence)
	partial := l.partial.Len() > 0 && show
	if partial {
		n--
	}
	out := slices.Clone(l.lines[max(len(l.lines)-n, 0):])
	if partial {
		out = append(out, live)
	}
	return out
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

// Detail returns a run and the last n lines of its activity log; run is nil for an unknown id.
func (r *Reducer) Detail(id string, n int) (run *runState, lines []string) {
	if run = r.find(id); run == nil {
		return nil, nil
	}
	return run, run.log.tail(n)
}
