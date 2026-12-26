package agent

import (
	"cmp"
	"slices"
	"strings"
	"sync"

	"github.com/agentnative-labs/agent-cli/internal/llm"
)

const (
	// InboxFromUser is the source of an inbox item the user typed while the turn was running.
	InboxFromUser = "user"
	// InboxFromReviewGate is the source of the review gate's nudge; it is not the user's text,
	// so it is neither stored in the conversation nor sent again as the user's message.
	InboxFromReviewGate = "review_gate"
)

// InboxItem is a message waiting for the primary agent.
type InboxItem struct {
	// Text is what the model receives.
	Text   string
	Images []llm.Image
	// Source says where the message came from, such as InboxFromUser.
	Source string
	// Display is the text shown for the message when it differs from Text; Summary is a
	// short description of the attachments for display. Neither is sent to the model.
	Display string
	Summary string
}

// Shown is the text a user sees for the item.
func (it InboxItem) Shown() string { return cmp.Or(it.Display, it.Text) }

// Inbox hands messages to a running primary agent. The caller of Run owns it and pushes
// from any goroutine; the loop takes the items where the protocol allows a user message.
// The zero value is ready to use. Methods on a nil Inbox behave as an always empty one.
type Inbox struct {
	mu     sync.Mutex
	items  []queuedItem
	keys   uint64
	closed bool
	// signal is closed by an interrupt request and replaced when the items are taken, so a
	// request is consumed with the items it was made for and cannot cancel a later step.
	signal    chan struct{}
	requested bool
	// wake gets a token on every push, for the bridge's writer.
	wake chan struct{}
}

// queuedItem is an item with the bridge's bookkeeping: sent means written to Claude Code
// and not delivered yet, which still counts as waiting.
type queuedItem struct {
	InboxItem
	key  uint64
	sent bool
}

// Push appends an item; it reports false when the turn has already ended its last check,
// in which case the caller keeps the item.
func (b *Inbox) Push(it InboxItem) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return false
	}
	b.keys++
	b.items = append(b.items, queuedItem{InboxItem: it, key: b.keys})
	select {
	case b.wakeLocked() <- struct{}{}:
	default:
	}
	return true
}

// Pending is the first line of each waiting item's displayed text, in order.
func (b *Inbox) Pending() []string {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]string, len(b.items))
	for i, it := range b.items {
		out[i], _, _ = strings.Cut(it.Shown(), "\n")
	}
	return out
}

// Take removes and returns every waiting item and consumes an interrupt request.
func (b *Inbox) Take() []InboxItem {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	var items []InboxItem
	for _, it := range b.items {
		items = append(items, it.InboxItem)
	}
	b.items = nil
	b.takeInterruptLocked()
	return items
}

// CloseIfEmpty is the loop's final check before a turn ends: when nothing is waiting it
// closes the inbox, so a later Push is rejected instead of lost, and reports true.
func (b *Inbox) CloseIfEmpty() bool {
	if b == nil {
		return true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.items) > 0 {
		return false
	}
	b.closed = true
	return true
}

// waiting reports whether any item waits, written to Claude Code or not.
func (b *Inbox) waiting() bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.items) > 0
}

// Reopen accepts pushes again, for the next turn. Its run starts a new process that has
// written nothing, so no item counts as sent.
func (b *Inbox) Reopen() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = false
	for i := range b.items {
		b.items[i].sent = false
	}
}

// RequestInterrupt asks the loop to deliver the waiting items now. It does nothing and
// reports false when nothing is waiting.
func (b *Inbox) RequestInterrupt() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.items) == 0 {
		return false
	}
	if !b.requested {
		close(b.signalLocked())
		b.requested = true
	}
	return true
}

// interrupted is closed when an interrupt is requested for the items waiting now.
func (b *Inbox) interrupted() <-chan struct{} {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.signalLocked()
}

func (b *Inbox) signalLocked() chan struct{} {
	if b.signal == nil {
		b.signal = make(chan struct{})
	}
	return b.signal
}

func (b *Inbox) takeInterruptLocked() {
	if b.requested {
		b.signal, b.requested = nil, false
	}
}

func (b *Inbox) wakeLocked() chan struct{} {
	if b.wake == nil {
		b.wake = make(chan struct{}, 1)
	}
	return b.wake
}

// The methods below serve the Claude Code bridge, which writes an item to Claude Code
// before Claude Code delivers it, so an item stays waiting until its delivery.

// send returns the items not written yet and marks them sent.
func (b *Inbox) send() []queuedItem {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []queuedItem
	for i := range b.items {
		if !b.items[i].sent {
			b.items[i].sent = true
			out = append(out, b.items[i])
		}
	}
	return out
}

// delivered removes the item with key; ok is false when it is gone already.
func (b *Inbox) delivered(key uint64) (InboxItem, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i, it := range b.items {
		if it.key == key {
			b.items = append(b.items[:i], b.items[i+1:]...)
			return it.InboxItem, true
		}
	}
	return InboxItem{}, false
}

// unsend marks the items with keys as not written, for the next process or the caller.
func (b *Inbox) unsend(keys []uint64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := range b.items {
		if slices.Contains(keys, b.items[i].key) {
			b.items[i].sent = false
		}
	}
}

// woken receives after a push.
func (b *Inbox) woken() <-chan struct{} {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.wakeLocked()
}

// takeInterrupt consumes an interrupt request the bridge has acted on.
func (b *Inbox) takeInterrupt() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.takeInterruptLocked()
}
