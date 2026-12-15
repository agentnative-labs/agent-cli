package agent

import (
	"github.com/semiherdogan/agent-cli/internal/claudecode"
	"github.com/semiherdogan/agent-cli/internal/llm"
)

// bridgeQueue feeds the run's inbox to an interactive Claude Code process. Claude Code calls
// back from the goroutine running the process, so recording in r.bridged keeps the order
// in which messages and replies happened.
type bridgeQueue struct{ r *run }

func (q bridgeQueue) Unsent() []claudecode.Queued {
	items := q.r.Inbox.send()
	out := make([]claudecode.Queued, len(items))
	for i, it := range items {
		out[i] = claudecode.Queued{Key: it.key, Text: it.Text, Images: mcpImages(it.Images)}
	}
	return out
}

// Delivered records the message where Claude Code handed it to the model and shows it.
func (q bridgeQueue) Delivered(key uint64) {
	it, ok := q.r.Inbox.delivered(key)
	if !ok {
		return
	}
	q.r.bridged = append(q.r.bridged, llm.Message{Role: llm.RoleUser, Content: it.Text})
	q.r.emit(Event{Kind: EventUserMessage, Text: it.Shown(), Summary: it.Summary, Source: it.Source})
}

func (q bridgeQueue) Unsend(keys []uint64)       { q.r.Inbox.unsend(keys) }
func (q bridgeQueue) Finish() bool               { return q.r.Inbox.CloseIfEmpty() }
func (q bridgeQueue) Wake() <-chan struct{}      { return q.r.Inbox.woken() }
func (q bridgeQueue) Interrupt() <-chan struct{} { return q.r.Inbox.interrupted() }
func (q bridgeQueue) TakeInterrupt()             { q.r.Inbox.takeInterrupt() }
