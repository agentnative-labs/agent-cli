package tui

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/agentnative-labs/agent-cli/internal/agent"
)

const (
	queuedPrefix = "queued: "
	queuedHint   = keyEnter + " again to send now" + separator + keyEsc + " cancels the turn"
	// queueJoin separates queued messages merged into one, or put back into the input.
	queueJoin       = "\n\n"
	queueRestored   = "queued messages returned to the input"
	queueImagesLost = "images of queued messages cannot be restored; attach them again"
	interruptedMark = "[interrupted]"
	// reviewGateLabel marks the review gate's nudge, which the user did not type.
	reviewGateLabel = "review gate: "
)

// queueState holds the messages typed while a turn runs. The inbox hands them to the running
// primary; held keeps the ones it rejected because the turn was already ending.
type queueState struct {
	inbox *agent.Inbox
	held  []agent.InboxItem
}

func (q *queueState) box() *agent.Inbox {
	if q.inbox == nil {
		q.inbox = &agent.Inbox{}
	}
	return q.inbox
}

// open makes the inbox accept messages for the turn that starts.
func (q *queueState) open() *agent.Inbox {
	q.box().Reopen()
	return q.inbox
}

// enqueue hands a composed message to the running turn.
func (m *Model) enqueue(t userTurn) {
	it := agent.InboxItem{Text: t.prompt, Images: t.images, Source: agent.InboxFromUser, Display: t.text, Summary: strings.Join(t.shown, "\n")}
	if !m.queue.box().Push(it) {
		m.queue.held = append(m.queue.held, it)
	}
}

// queueLines are the faint lines under the input: one per waiting message, read from the inbox
// itself so a delivered message disappears, then the key hint.
func (m *Model) queueLines() []string {
	waiting := m.queue.inbox.Pending()
	for _, it := range m.queue.held {
		first, _, _ := strings.Cut(it.Shown(), "\n")
		waiting = append(waiting, first)
	}
	if len(waiting) == 0 {
		return nil
	}
	lines := make([]string, 0, len(waiting)+1)
	for _, w := range waiting {
		lines = append(lines, fitWidth(m.width, dim.Render(queuedPrefix+expandTabs(sanitize(w)))))
	}
	return append(lines, fitWidth(m.width, dim.Render(queuedHint)))
}

// leftovers deals with the messages still waiting when a turn ends: after a successful turn
// they become the next one, merged; after a cancelled or failed one they go back into the input.
// A quit drops them.
func (m *Model) leftovers(err error, lines []string) ([]string, *userTurn) {
	items := append(m.queue.box().Take(), m.queue.held...)
	m.queue.held = nil
	// A nudge Claude Code never took up belongs to its turn and must not come back as the user's message.
	items = slices.DeleteFunc(items, func(it agent.InboxItem) bool { return it.Source == agent.InboxFromReviewGate })
	switch {
	case len(items) == 0 || m.quitting:
		return lines, nil
	case err == nil:
		next := merged(items)
		return lines, &next
	}
	return m.restore(items, lines), nil
}

func (m *Model) startNext(next *userTurn) tea.Cmd {
	if next == nil {
		return nil
	}
	return m.startTurn(*next)
}

func merged(items []agent.InboxItem) userTurn {
	var t userTurn
	texts, prompts := make([]string, len(items)), make([]string, len(items))
	for i, it := range items {
		texts[i], prompts[i] = it.Shown(), it.Text
		t.images = append(t.images, it.Images...)
		if it.Summary != "" {
			t.shown = append(t.shown, strings.Split(it.Summary, "\n")...)
		}
	}
	t.text, t.prompt = strings.Join(texts, queueJoin), strings.Join(prompts, queueJoin)
	return t
}

// restore puts the texts after what was typed meanwhile; image data cannot go back into the input.
func (m *Model) restore(items []agent.InboxItem, lines []string) []string {
	var texts []string
	if typed := m.input.Value(); strings.TrimSpace(typed) != "" {
		texts = append(texts, typed)
	}
	lost := false
	for _, it := range items {
		texts = append(texts, it.Shown())
		lost = lost || len(it.Images) > 0
	}
	m.input.SetValue(strings.Join(texts, queueJoin))
	lines = append(lines, dim.Render(queueRestored))
	if lost {
		lines = append(lines, styleWarning.Render(warningPrefix+queueImagesLost))
	}
	return lines
}

// inbound commits an inbox delivery: an interrupted request leaves a marker under its partial
// text, and a delivered message is printed like a submitted one, the reply starting below it.
func (r *Reducer) inbound(ev agent.Event, out []string) []string {
	streamed := r.msg.started || r.tail.partial.Len() > 0 || len(r.msg.table) > 0
	out = r.endMessage(out)
	if ev.Kind == agent.EventInterrupted {
		if streamed {
			out = append(out, replyIndent+dim.Render(interruptedMark))
		}
		return out
	}
	r.last = blockNone
	if ev.Source == agent.InboxFromReviewGate {
		return append(out, "", dim.Render(reviewGateLabel+ev.Text))
	}
	out = append(append(out, ""), r.userLines(ev.Text)...)
	if ev.Summary == "" {
		return out
	}
	return append(out, attachmentLines(strings.Split(ev.Summary, "\n"))...)
}

// attachmentLines are the faint lines under a user message, one per attached image.
func attachmentLines(shown []string) []string {
	out := make([]string, len(shown))
	for i, line := range shown {
		out[i] = dim.Render(indent + line)
	}
	return out
}
