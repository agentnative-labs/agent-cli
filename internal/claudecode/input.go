package claudecode

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"sync"

	"github.com/agentnative-labs/agent-cli/internal/mcp"
)

const (
	contentText        = "text"
	contentImage       = "image"
	sourceBase64       = "base64"
	lineControlRequest = "control_request"
	subtypeInterrupt   = "interrupt"
)

type textBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type imageSource struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type"`
	Data      string `json:"data"`
}

type imageBlock struct {
	Type   string      `json:"type"`
	Source imageSource `json:"source"`
}

// userMessage is the stream-json user line: a text block and one image block per image.
// An interactive run gives every line a uuid, which Claude Code's replay and lifecycle lines name.
func userMessage(uuid, prompt string, images []mcp.Image) []byte {
	type message struct {
		Role    string `json:"role"`
		Content []any  `json:"content"`
	}
	content := []any{textBlock{Type: contentText, Text: prompt}}
	for _, img := range images {
		content = append(content, imageBlock{Type: contentImage, Source: imageSource{Type: sourceBase64, MediaType: img.MIME, Data: base64.StdEncoding.EncodeToString(img.Data)}})
	}
	data, _ := json.Marshal(struct {
		Type    string  `json:"type"`
		UUID    string  `json:"uuid,omitempty"`
		Message message `json:"message"`
	}{lineUser, uuid, message{Role: lineUser, Content: content}})
	return append(data, '\n')
}

// interruptRequest is the control line that stops Claude Code's running turn.
func interruptRequest(id string) []byte {
	type request struct {
		Subtype string `json:"subtype"`
	}
	data, _ := json.Marshal(struct {
		Type      string  `json:"type"`
		RequestID string  `json:"request_id"`
		Request   request `json:"request"`
	}{lineControlRequest, id, request{subtypeInterrupt}})
	return append(data, '\n')
}

// stdinWriter owns the process's stdin: lines are written in order from its own goroutine,
// so a large line or a child that stops reading never blocks the caller.
type stdinWriter struct {
	w       io.WriteCloser
	mu      sync.Mutex
	queue   [][]byte
	closing bool
	ready   chan struct{}
	done    chan struct{}
}

func newStdinWriter(w io.WriteCloser) *stdinWriter {
	s := &stdinWriter{w: w, ready: make(chan struct{}, 1), done: make(chan struct{})}
	go s.run()
	return s
}

// send queues a line; it is dropped once close was called.
func (s *stdinWriter) send(line []byte) {
	s.mu.Lock()
	if !s.closing {
		s.queue = append(s.queue, line)
	}
	s.mu.Unlock()
	s.signal()
}

// close closes stdin after the queued lines; it may be called more than once.
func (s *stdinWriter) close() {
	s.mu.Lock()
	s.closing = true
	s.mu.Unlock()
	s.signal()
}

// wait returns once stdin is closed.
func (s *stdinWriter) wait() { <-s.done }

func (s *stdinWriter) signal() {
	select {
	case s.ready <- struct{}{}:
	default:
	}
}

func (s *stdinWriter) run() {
	defer close(s.done)
	defer func() { _ = s.w.Close() }()
	for range s.ready {
		s.mu.Lock()
		lines, closing := s.queue, s.closing
		s.queue = nil
		s.mu.Unlock()
		for _, line := range lines {
			// A failed write means the child is gone; what is left can never be read.
			if _, err := s.w.Write(line); err != nil {
				s.close()
				return
			}
		}
		if closing {
			return
		}
	}
}
