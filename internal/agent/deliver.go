package agent

import (
	"context"
	"errors"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

// interruptedResult is the result of a call an interrupt kept from starting, and the line
// added to the real result of a call it cut short.
const interruptedResult = "interrupted by user"

// errInterrupted is the cause of a step context the user's interrupt request cancelled.
var errInterrupted = errors.New(interruptedResult)

// withInterrupt derives a context that an interrupt request on the inbox cancels; stop ends
// the watch and reports whether the request cancelled it. Without an inbox it is ctx itself.
func (r *run) withInterrupt(ctx context.Context) (context.Context, func() bool) {
	if r.Inbox == nil {
		return ctx, func() bool { return false }
	}
	signal := r.Inbox.interrupted()
	ictx, cancel := context.WithCancelCause(ctx)
	quit, exited := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(exited)
		select {
		case <-signal:
			cancel(errInterrupted)
		case <-quit:
		}
	}()
	return ictx, func() bool {
		close(quit)
		<-exited
		fired := interruptedBy(ictx)
		cancel(nil)
		return fired
	}
}

func interruptedBy(ctx context.Context) bool {
	return errors.Is(context.Cause(ctx), errInterrupted)
}

// stream sends one model request. An interrupt cancels it: its partial reply is dropped,
// the waiting messages are appended and the request is sent again, which costs no step.
func (r *run) stream(ctx context.Context, req *llm.Request) (llm.Response, error) {
	for {
		r.emit(Event{Kind: EventWaiting})
		req.Messages = r.Conversation.Messages
		sctx, stop := r.withInterrupt(ctx)
		resp, err := r.Client.Stream(sctx, *req, r.onDelta)
		if !stop() || err == nil || ctx.Err() != nil {
			return resp, r.adviseSignIn(err)
		}
		r.emit(Event{Kind: EventInterrupted})
		r.deliver()
	}
}

// runCalls executes a step's tool calls under a context an interrupt request cancels; the
// run context itself is left alone, so the turn continues.
func (r *run) runCalls(ctx context.Context, calls []llm.ToolCall) ([]tool.Result, []time.Time) {
	ictx, stop := r.withInterrupt(ctx)
	defer stop()
	return r.execute(ictx, calls)
}

// notRun is the result of a call that never started.
func notRun(ctx context.Context) tool.Result {
	if interruptedBy(ctx) {
		return tool.Result{Text: interruptedResult, IsError: true}
	}
	return tool.Result{Text: cancelledResult, IsError: true}
}

// noteInterrupt keeps the real result of a call the interrupt cut short and says so, since
// a write or an edit may have completed and must not be reported as not done.
func noteInterrupt(ctx context.Context, res tool.Result) tool.Result {
	if interruptedBy(ctx) {
		res.Text += "\n" + interruptedResult
	}
	return res
}

// deliver appends the waiting messages as user messages, in order, then reports each. The
// gate's nudge is synthetic, so it is dropped at turn end and never stored as the user's text.
func (r *run) deliver() {
	items := r.Inbox.Take()
	// The delivery time, not when it was typed, so times follow the order of the messages.
	now := r.now()
	for _, it := range items {
		r.Conversation.Messages = append(r.Conversation.Messages, llm.Message{Role: llm.RoleUser, Content: it.Text, Images: it.Images, Synthetic: it.Source == InboxFromReviewGate, Time: now})
	}
	for _, it := range items {
		r.emit(Event{Kind: EventUserMessage, Text: it.Shown(), Summary: it.Summary, Source: it.Source})
	}
}
