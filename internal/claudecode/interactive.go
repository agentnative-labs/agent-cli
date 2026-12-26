package claudecode

import (
	"bufio"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/mcp"
	"github.com/agentnative-labs/agent-cli/internal/session"
)

const (
	stateStarted   = "started"
	stateCompleted = "completed"
	// stateCancelled ends the lines of a turn an interrupt stopped (measured on 2.1.347).
	stateCancelled = "cancelled"
	// confirmWait bounds the wait for completed lifecycle lines, which can trail the result
	// of the turn that consumed their message by a few milliseconds.
	confirmWait = 300 * time.Millisecond
	// unconfirmedWait bounds the wait, after a result and with nothing running, for a written
	// message Claude Code never takes up (stdin is then closed) and for an interrupt it never answers.
	unconfirmedWait = 5 * time.Second
)

// Queued is a message for a running interactive run.
type Queued struct {
	Key    uint64
	Text   string
	Images []mcp.Image
}

// Queue feeds an interactive run with messages that arrive while it runs. Its methods are
// called from the goroutine that calls Run. A written message stays waiting until Claude
// Code hands it to the model, so the caller keeps showing it and it can still be interrupted for.
type Queue interface {
	// Unsent returns the messages not written yet and marks them written.
	Unsent() []Queued
	// Delivered reports the moment Claude Code hands a message to the model.
	Delivered(key uint64)
	// Unsend marks written messages as waiting to be written again.
	Unsend(keys []uint64)
	// Finish ends the run when nothing is waiting; a message offered later is refused.
	Finish() bool
	// Wake receives after a message arrives.
	Wake() <-chan struct{}
	// Interrupt is closed when the user asks for the waiting messages to be sent now;
	// TakeInterrupt consumes the request.
	Interrupt() <-chan struct{}
	TakeInterrupt()
}

// written is a message line Claude Code has not reported completed yet.
type written struct {
	key       uint64
	delivered bool
}

// driver runs an interactive process: it writes queued messages, follows their replay and
// lifecycle lines, interrupts on request and decides when the run is finished.
type driver struct {
	p           *parser
	in          *stdinWriter
	q           Queue
	sink        Sink
	cancelCalls func()
	lines       map[string]*written
	// active is a turn in progress: from the first line of a turn until its result.
	active   bool
	finished bool
	failed   bool
	// taken means Claude Code's session holds part of this run: a line was delivered or a
	// turn succeeded. A crash afterwards still leaves the session behind.
	taken bool
	// interruptID is the request id of the interrupt in flight; acked means its
	// control_response arrived. Claude Code may act on a request only in the turn after the
	// one it was sent for, so the state outlives a result that came before the response.
	interruptID string
	acked       bool
	// quiet is when the run last went idle: a result, or a message written after it.
	quiet time.Time
	timer *time.Timer
	// final decides the outcome: the last reply, the failure, or nil when the process
	// ended without the run finishing.
	final *streamLine
}

func newDriver(p *parser, in *stdinWriter, params Params, sink Sink, cancelCalls func()) *driver {
	d := &driver{p: p, in: in, q: params.Queue, sink: sink, cancelCalls: cancelCalls, lines: map[string]*written{}, active: true, timer: time.NewTimer(0)}
	d.timer.Stop()
	p.observe = d.observe
	in.send(userMessage(session.NewID(), params.Prompt, params.Images))
	d.write()
	return d
}

// readLines sends stdout's lines until EOF, then closes the channel.
func readLines(r *bufio.Reader) <-chan []byte {
	out := make(chan []byte)
	go func() {
		defer close(out)
		for {
			data, err := r.ReadBytes('\n')
			if len(data) > 0 {
				out <- data
			}
			if err != nil {
				return
			}
		}
	}()
	return out
}

// run handles stdout until EOF; a fatal parse error is returned at once.
func (d *driver) run(lines <-chan []byte) error {
	for {
		var wake, interrupt <-chan struct{}
		if !d.finished {
			wake, interrupt = d.q.Wake(), d.q.Interrupt()
		}
		select {
		case data, ok := <-lines:
			if !ok {
				if !d.finished && !d.failed {
					d.final = nil
				}
				return nil
			}
			if err := d.p.handle(data); err != nil {
				return err
			}
		case <-wake:
			d.write()
		case <-interrupt:
			d.interrupt()
		case <-d.timer.C:
		}
		d.check()
	}
}

// end hands every written, undelivered message back to the queue and returns the outcome.
func (d *driver) end() *streamLine {
	d.timer.Stop()
	d.q.Unsend(d.undelivered())
	return d.final
}

func (d *driver) write() {
	if d.finished {
		return
	}
	for _, m := range d.q.Unsent() {
		id := session.NewID()
		d.lines[id] = &written{key: m.Key}
		d.in.send(userMessage(id, m.Text, m.Images))
		if !d.active {
			d.quiet = time.Now()
		}
	}
}

// interrupt writes every waiting message, then the interrupt request. Without a turn running
// or with every written message already delivered there is nothing to interrupt for.
func (d *driver) interrupt() {
	d.q.TakeInterrupt()
	d.write()
	if d.finished || !d.active || d.p.interrupting || len(d.undelivered()) == 0 {
		return
	}
	d.interruptID = session.NewID()
	d.in.send(interruptRequest(d.interruptID))
	d.p.interrupting = true
}

func (d *driver) clearInterrupt() {
	d.interruptID, d.acked, d.p.interrupting = "", false, false
}

func (d *driver) observe(l *streamLine) {
	switch l.Type {
	case lineLifecycle:
		d.lifecycle(l)
	case lineControlResponse:
		if d.interruptID == "" || l.Response == nil || l.Response.RequestID != d.interruptID {
			return
		}
		if l.Response.Subtype != subtypeSuccess {
			// Refused: nothing was given up, so a later error result is a real failure.
			d.clearInterrupt()
			return
		}
		// Claude Code has given up the turn's calls; this stops those it sent no cancel
		// notification for, such as a subagent. Not earlier: a call cut short before Claude
		// Code took the interrupt would hand it a cancelled result to carry on with.
		d.acked = true
		d.cancelCalls()
		if !d.active {
			// Answered while idle: the interrupt stopped nothing.
			d.clearInterrupt()
		}
	case lineUser:
		d.active = true
		if w := d.lines[l.UUID]; l.IsReplay && w != nil && !w.delivered {
			w.delivered = true
			d.deliver(w.key)
		}
	case lineSystem:
		if l.Subtype == subtypeInit {
			d.active = true
		}
	case lineStreamEvent, lineAssistant:
		d.active = true
	case lineResult:
		d.result(l)
	}
}

func (d *driver) lifecycle(l *streamLine) {
	switch l.State {
	case stateStarted:
		d.active = true
	case stateCompleted, stateCancelled:
		w := d.lines[l.CommandUUID]
		if w == nil {
			return
		}
		delete(d.lines, l.CommandUUID)
		switch {
		case w.delivered:
		case l.State == stateCompleted:
			// Consumed without a replay all the same; writing it again would repeat it.
			d.deliver(w.key)
		default:
			// Dropped before the model saw it: waiting again, so it is written anew.
			d.q.Unsend([]uint64{w.key})
		}
	}
}

func (d *driver) result(l *streamLine) {
	interrupted := d.p.interrupting
	d.active, d.quiet = false, time.Now()
	if d.acked {
		d.clearInterrupt()
	}
	if d.failed {
		return
	}
	if _, err := l.outcome(); err != nil {
		if interrupted && l.Subtype == subtypeDuringExecution {
			d.sink(Event{Kind: EventInterrupted})
			if d.final == nil {
				d.final = &streamLine{}
			}
			return
		}
		d.final, d.failed = l, true
		d.finish()
		return
	}
	d.final, d.taken = l, true
	d.sink(Event{Kind: EventReply, Text: l.Result})
}

func (d *driver) deliver(key uint64) {
	d.taken = true
	d.q.Delivered(key)
}

// check applies the finish rule while idle: wait for an unanswered interrupt and trailing
// completions, give up on unconfirmed messages after a bounded quiet time, else finish once
// the queue has nothing waiting.
func (d *driver) check() {
	if d.finished || d.active {
		return
	}
	quiet := time.Since(d.quiet)
	if d.p.interrupting {
		if quiet < unconfirmedWait {
			d.timer.Reset(unconfirmedWait - quiet)
			return
		}
		d.clearInterrupt()
	}
	undelivered := d.undelivered()
	switch {
	case len(undelivered) > 0 && quiet < unconfirmedWait:
		d.timer.Reset(unconfirmedWait - quiet)
		return
	case len(undelivered) > 0:
		// Claude Code may still take a line up after stdin closes; end hands back only what
		// it never did, so the line is neither lost nor sent twice.
		d.finish()
		return
	case len(d.lines) > 0 && quiet < confirmWait:
		d.timer.Reset(confirmWait - quiet)
		return
	}
	clear(d.lines)
	if d.q.Finish() {
		d.finish()
		return
	}
	d.write()
	// A line written again after a cancelled lifecycle needs the give-up armed, since
	// Claude Code may print nothing more.
	if len(d.undelivered()) > 0 {
		d.timer.Reset(unconfirmedWait - time.Since(d.quiet))
	}
}

// finish closes stdin; Claude Code then exits and the remaining output is read to EOF.
func (d *driver) finish() {
	d.finished = true
	d.timer.Stop()
	d.in.close()
}

func (d *driver) undelivered() []uint64 {
	var keys []uint64
	for _, w := range d.lines {
		if !w.delivered {
			keys = append(keys, w.key)
		}
	}
	return keys
}
