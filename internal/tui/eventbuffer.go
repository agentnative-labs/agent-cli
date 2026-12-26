package tui

import (
	"sync"

	"github.com/agentnative-labs/agent-cli/internal/agent"
)

// eventBuffer is the agent sink. The run appends from many goroutines and the
// model drains it on ticks, so intake does not depend on Program.Send under load.
type eventBuffer struct {
	mu     sync.Mutex
	events []agent.Event
}

func (b *eventBuffer) push(ev agent.Event) {
	b.mu.Lock()
	b.events = append(b.events, ev)
	b.mu.Unlock()
}

// drain returns the buffered events and keeps spare as the next buffer, so two
// slices are reused instead of allocating per tick.
func (b *eventBuffer) drain(spare []agent.Event) []agent.Event {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := b.events
	b.events = spare[:0]
	return out
}
