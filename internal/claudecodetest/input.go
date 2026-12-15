package claudecodetest

import (
	"bufio"
	"encoding/json"
	"io"
	"sync"
	"time"
)

const (
	lineUser           = "user"
	lineControlRequest = "control_request"
	// controlBacklog bounds interrupt requests not acted on yet.
	controlBacklog = 16
)

// inLine is a user line the fake received.
type inLine struct {
	UUID   string
	Text   string
	Blocks []Block
}

// input holds what arrived on stdin after the first line: user lines waiting to be taken
// up, interrupt request ids, and EOF.
type input struct {
	mu       sync.Mutex
	held     []inLine
	received int
	arrived  chan struct{}
	ctrl     chan string
	// late takes the interrupt requests that LateInterrupt holds back from ctrl.
	late chan string
	eof  chan struct{}
}

// listen starts reading stdin and returns its first user line.
func (f *fake) listen(r io.Reader) inLine {
	f.in = input{arrived: make(chan struct{}, 1), ctrl: make(chan string, controlBacklog), late: make(chan string, controlBacklog), eof: make(chan struct{})}
	first := make(chan inLine, 1)
	go f.read(bufio.NewReader(r), first)
	return <-first
}

func (f *fake) read(r *bufio.Reader, first chan<- inLine) {
	defer close(f.in.eof)
	sent, ignore, late := false, false, false
	for {
		data, err := r.ReadBytes('\n')
		if len(data) > 0 {
			var l struct {
				Type      string `json:"type"`
				UUID      string `json:"uuid"`
				RequestID string `json:"request_id"`
				Message   struct {
					Content []Block `json:"content"`
				} `json:"message"`
			}
			_ = json.Unmarshal(data, &l)
			f.mu.Lock()
			f.rec.Input = append(f.rec.Input, l.Type)
			f.mu.Unlock()
			line := inLine{UUID: l.UUID, Blocks: l.Message.Content}
			if len(line.Blocks) > 0 {
				line.Text = line.Blocks[0].Text
			}
			switch {
			case !sent:
				// The first line is the prompt whatever it holds, as Claude Code reads it.
				s := parseScript(line.Text)
				sent, ignore, late = true, s.IgnoreLines, s.LateInterrupt
				f.lifecycle([]inLine{line}, stateQueued)
				first <- line
			case l.Type == lineControlRequest:
				f.mu.Lock()
				f.rec.Interrupts++
				f.mu.Unlock()
				f.save()
				if late {
					f.in.late <- l.RequestID
					f.in.add(inLine{}, false)
				} else {
					f.in.ctrl <- l.RequestID
				}
			case l.Type == lineUser:
				f.lifecycle([]inLine{line}, stateQueued)
				f.mu.Lock()
				f.rec.Lines = append(f.rec.Lines, line.Text)
				f.mu.Unlock()
				f.save()
				f.in.add(line, !ignore)
			}
		}
		if err != nil {
			break
		}
	}
	if !sent {
		first <- inLine{}
	}
	f.mu.Lock()
	f.rec.StdinClosed = true
	f.mu.Unlock()
	f.save()
}

func (in *input) add(l inLine, hold bool) {
	in.mu.Lock()
	in.received++
	if hold {
		in.held = append(in.held, l)
	}
	in.mu.Unlock()
	select {
	case in.arrived <- struct{}{}:
	default:
	}
}

func (in *input) take() []inLine {
	in.mu.Lock()
	defer in.mu.Unlock()
	held := in.held
	in.held = nil
	return held
}

func (in *input) heldUUIDs() []string {
	in.mu.Lock()
	defer in.mu.Unlock()
	out := []string{}
	for _, l := range in.held {
		out = append(out, l.UUID)
	}
	return out
}

// awaitLate waits, bounded, for an interrupt request LateInterrupt held back.
func (in *input) awaitLate() (string, bool) {
	select {
	case id := <-in.late:
		return id, true
	case <-time.After(configWait):
		return "", false
	}
}

// await waits, bounded, until n lines after the first have arrived; an interrupt request
// that comes first is returned instead.
func (f *fake) await(n int) (string, bool) {
	deadline := time.After(configWait)
	for {
		f.in.mu.Lock()
		got := f.in.received
		f.in.mu.Unlock()
		if got >= n {
			return "", false
		}
		select {
		case <-f.in.arrived:
		case id := <-f.in.ctrl:
			return id, true
		case <-f.in.eof:
			return "", false
		case <-deadline:
			return "", false
		}
	}
}

// next waits for held lines to start the next turn with, answering an interrupt that finds
// no turn running; it reports false at EOF with nothing held. LateTakeUp waits for EOF.
func (f *fake) next() ([]inLine, bool) {
	for {
		if !f.opts.LateTakeUp {
			if held := f.in.take(); len(held) > 0 {
				return held, true
			}
		}
		select {
		case <-f.in.arrived:
		case id := <-f.in.ctrl:
			f.controlResponse(id, []string{})
		case <-f.in.eof:
			held := f.in.take()
			return held, len(held) > 0
		}
	}
}
