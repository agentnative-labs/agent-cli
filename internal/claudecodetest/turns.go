package claudecodetest

import (
	"time"
)

const (
	stateQueued    = "queued"
	stateStarted   = "started"
	stateCompleted = "completed"
	stateCancelled = "cancelled"

	lineResult             = "result"
	lineControlResponse    = "control_response"
	lineLifecycle          = "command_lifecycle"
	subtypeSuccess         = "success"
	subtypeDuringExecution = "error_during_execution"
	methodCancelled        = "notifications/cancelled"
	reasonInterrupted      = "interrupted"
	blockText              = "text"
	blockToolResult        = "tool_result"
	roleUser               = "user"
	// lateCompletion is how long after the result LateCompletion prints completed lines.
	lateCompletion = 50 * time.Millisecond
	// The texts Claude Code 2.1.347 puts into the transcript when an interrupt ends a turn.
	rejectedToolUse          = "The user doesn't want to proceed with this tool use. The tool use was rejected (eg. if it was a file edit, the new_string was NOT written to the file). STOP what you are doing and wait for the user to tell you how to proceed."
	InterruptedForToolUse    = "[Request interrupted by user for tool use]"
	InterruptedWhileStreamed = "[Request interrupted by user]"
)

// converse runs one turn per batch of user lines, as Claude Code does with stdin open: a
// line that arrives during a tool call joins that turn, any other starts the next turn.
func (f *fake) converse(s Script, first inLine) {
	lines := []inLine{first}
	more, interrupted := f.session(s, lines, false)
	for more {
		next, ok := f.next()
		if !ok {
			return
		}
		lines, s = next, parseScript(next[len(next)-1].Text)
		more, interrupted = f.session(s, lines, interrupted)
	}
}

// session runs one turn for lines; more is false when the script ends the process without
// a result, interrupted when an interrupt ended the turn.
func (f *fake) session(s Script, lines []inLine, afterInterrupt bool) (more, interrupted bool) {
	// After an interrupt Claude Code replays the first held line before the turn's lifecycle
	// and init lines (measured on 2.1.347).
	early := 0
	if afterInterrupt {
		early = 1
		f.replayLines(lines[:early])
	}
	f.lifecycle(lines, stateStarted)
	f.init()
	f.replayLines(lines[early:])
	if f.opts.LateInterrupt && f.inits > 1 {
		if id, ok := f.in.awaitLate(); ok {
			f.interrupted(id, nil)
			f.lifecycle(lines, stateCancelled)
			return true, true
		}
	}
	consumed, last := lines, ""
	for i := 0; i < len(s.Turns); i++ {
		t := s.Turns[i]
		if f.turn(t) {
			f.lifecycle(consumed, stateCancelled)
			return true, true
		}
		last = t.Text
		if len(t.Calls) == 0 || f.opts.LateTakeUp {
			continue
		}
		// Lines held during the calls reach the model with their results; the turn goes on
		// with the script of the last of them.
		if held := f.in.take(); len(held) > 0 {
			f.lifecycle(held, stateStarted)
			f.replayLines(held)
			consumed = append(consumed, held...)
			s, i = parseScript(held[len(held)-1].Text), -1
		}
	}
	if s.NoResult {
		return false, false
	}
	res := Result{Subtype: subtypeSuccess, Text: last}
	if s.Result != nil {
		res = *s.Result
	}
	if !f.opts.LateCompletion {
		f.lifecycle(consumed, stateCompleted)
	}
	f.print(map[string]any{"type": lineResult, "subtype": res.Subtype, "is_error": res.IsError, "result": res.Text})
	if f.opts.LateCompletion {
		time.Sleep(lateCompletion)
		f.lifecycle(consumed, stateCompleted)
	}
	return true, false
}

type flight struct {
	id   int
	call Call
	done chan string
}

// runCalls runs a message's calls; an interrupt request abandons those still running,
// announcing the cancellation unless the call says NoCancel.
func (f *fake) runCalls(t Turn) ([]string, string, bool) {
	texts := make([]string, len(t.Calls))
	flights := make([]*flight, len(t.Calls))
	start := func(j int) {
		fl := &flight{id: f.newID(), call: t.Calls[j], done: make(chan string, 1)}
		flights[j] = fl
		f.calls.Go(func() { fl.done <- f.callTool(fl.id, fl.call) })
	}
	for j := range t.Calls {
		if t.Parallel {
			start(j)
		}
	}
	for j := range t.Calls {
		if flights[j] == nil {
			start(j)
		}
		select {
		case texts[j] = <-flights[j].done:
		case id := <-f.in.ctrl:
			for _, fl := range flights {
				if fl != nil && len(fl.done) == 0 && !fl.call.NoCancel {
					_, _ = f.rpc(methodCancelled, map[string]any{"requestId": fl.id, "reason": reasonInterrupted}, notification)
				}
			}
			return nil, id, true
		}
	}
	return texts, "", false
}

// interrupted ends the turn like an interrupt does: the control response naming the held
// lines, the synthetic transcript entries, then an error result without text.
func (f *fake) interrupted(id string, toolIDs []string) {
	f.controlResponse(id, f.in.heldUUIDs())
	for _, tid := range toolIDs {
		f.print(map[string]any{"type": lineUser, "message": map[string]any{"role": roleUser, "content": []map[string]any{{"type": blockToolResult, "tool_use_id": tid, "content": rejectedToolUse, "is_error": true}}}})
	}
	text := InterruptedWhileStreamed
	if len(toolIDs) > 0 {
		text = InterruptedForToolUse
	}
	f.print(map[string]any{"type": lineUser, "message": map[string]any{"role": roleUser, "content": []map[string]string{{"type": blockText, "text": text}}}})
	f.print(map[string]any{"type": lineResult, "subtype": subtypeDuringExecution, "is_error": true})
}

func (f *fake) controlResponse(id string, stillQueued []string) {
	f.print(map[string]any{"type": lineControlResponse, "response": map[string]any{"subtype": subtypeSuccess, "request_id": id,
		"response": map[string]any{"still_queued": stillQueued}}})
}

func (f *fake) lifecycle(lines []inLine, state string) {
	for _, l := range lines {
		if f.replay && l.UUID != "" {
			f.print(map[string]any{"type": lineLifecycle, "command_uuid": l.UUID, "state": state})
		}
	}
}

func (f *fake) replayLines(lines []inLine) {
	for _, l := range lines {
		if f.replay && l.UUID != "" {
			f.print(map[string]any{"type": lineUser, "isReplay": true, "uuid": l.UUID, "message": map[string]any{"role": roleUser, "content": l.Blocks}})
		}
	}
}
