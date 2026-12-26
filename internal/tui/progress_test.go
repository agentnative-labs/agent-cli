package tui

import (
	"bytes"
	"fmt"
	"io"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

const (
	workingBytes = "\x1b]9;4;3\x07"
	idleBytes    = "\x1b]9;4;0\x07"
	progressMark = "\x1b]9;4"
	keyCtrlCRaw  = "\x03"
	keyCtrlDRaw  = "\x04"
)

var progressSeq = regexp.MustCompile(`\x1b\]9;4;[0-9]*\x07`)

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// program runs the real Bubble Tea program on pipes, so the raw output bytes can be checked.
type program struct {
	t    *testing.T
	in   *io.PipeWriter
	out  *syncBuffer
	slow slowTool
	done chan error
}

func startProgram(t *testing.T, prompt string, script ...llmtest.Handler) *program {
	t.Helper()
	return startProgramWith(t, Options{Header: []string{"header"}, Prompt: prompt}, nil, script...)
}

func startProgramWith(t *testing.T, opts Options, conv *agent.Conversation, script ...llmtest.Handler) *program {
	t.Helper()
	return startProgramFor(t, opts, conv, nil, script...)
}

// startProgramFor is startProgramWith with a last look at the run parameters, for a test that needs subagents.
func startProgramFor(t *testing.T, opts Options, conv *agent.Conversation, tweak func(*agent.RunParams), script ...llmtest.Handler) *program {
	t.Helper()
	p, params, in := newProgramParams(t, conv, tweak, script...)
	go func() { p.done <- Run(params, opts, in, p.out) }()
	return p
}

// newProgramParams prepares a program on pipes and its run parameters, and returns the input end to read from.
func newProgramParams(t *testing.T, conv *agent.Conversation, tweak func(*agent.RunParams), script ...llmtest.Handler) (*program, agent.RunParams, io.Reader) {
	t.Helper()
	srv := llmtest.New(t, script...)
	cfg := parseConfig(t, fmt.Sprintf("default_model: fake/model-x\nproviders:\n  fake:\n    base_url: %s\n", srv.URL))
	p := &program{t: t, out: &syncBuffer{}, slow: slowTool{started: make(chan struct{}, 4), release: make(chan struct{})}, done: make(chan error, 1)}
	params := agent.RunParams{
		Definition:   agent.Definition{Name: testAgent, Prompt: "test prompt", Tools: []string{slowName}},
		Conversation: conv,
		Tools:        tool.NewRegistry(p.slow),
		Config:       cfg,
		Client:       llm.NewClient(),
		Cwd:          t.TempDir(),
	}
	if tweak != nil {
		tweak(&params)
	}
	pr, pw := io.Pipe()
	p.in = pw
	t.Cleanup(func() { _ = pw.Close() })
	return p, params, pr
}

func (p *program) wait(what string, cond func() bool) {
	p.t.Helper()
	for deadline := time.Now().Add(waitTimeout); !cond(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			p.t.Fatalf("timed out waiting for %s; output %q", what, p.out.String())
		}
	}
}

func (p *program) idleSeen() bool { return strings.Contains(p.out.String(), idleBytes) }

func (p *program) send(keys string) {
	p.t.Helper()
	if _, err := p.in.Write([]byte(keys)); err != nil {
		p.t.Fatal(err)
	}
}

func (p *program) quit() string {
	p.t.Helper()
	p.send(keyCtrlDRaw)
	select {
	case err := <-p.done:
		if err != nil {
			p.t.Fatal(err)
		}
	case <-time.After(waitTimeout):
		p.t.Fatalf("program did not exit; output %q", p.out.String())
	}
	return p.out.String()
}

func wantProgress(t *testing.T, out string, want ...string) {
	t.Helper()
	got := progressSeq.FindAllString(out, -1)
	if strings.Join(got, "|") != strings.Join(want, "|") || strings.Count(out, progressMark) != len(want) {
		t.Fatalf("progress sequences %q, want %q", got, want)
	}
}

func TestProgressForEveryTurnEnd(t *testing.T) {
	cases := map[string]struct {
		script []llmtest.Handler
		finish func(p *program)
	}{
		"success": {[]llmtest.Handler{llmtest.TextReply("done")}, func(*program) {}},
		"failure": {[]llmtest.Handler{llmtest.Status(400, nil, "bad request")}, func(*program) {}},
		"cancel": {[]llmtest.Handler{slowCall("c1")}, func(p *program) {
			<-p.slow.started
			p.send(keyCtrlCRaw)
		}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			p := startProgram(t, "go", tc.script...)
			tc.finish(p)
			p.wait("idle sequence", p.idleSeen)
			wantProgress(t, p.quit(), workingBytes, idleBytes)
		})
	}
}

func TestProgressIdleOnQuitDuringTurn(t *testing.T) {
	p := startProgram(t, "go", slowCall("c1"))
	<-p.slow.started
	wantProgress(t, p.quit(), workingBytes, idleBytes)
}

// Run turns SIGHUP into a quit; the idle sequence must still be written for the running turn.
func TestProgressIdleOnSIGHUP(t *testing.T) {
	p := startProgram(t, "go", slowCall("c1"))
	<-p.slow.started
	if err := syscall.Kill(syscall.Getpid(), syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-p.done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(waitTimeout):
		t.Fatalf("program did not exit; output %q", p.out.String())
	}
	wantProgress(t, p.out.String(), workingBytes, idleBytes)
}

// A prompt that carries the progress sequences or other escapes must not forge them on the wire.
func TestProgressNotForgedByInitialPrompt(t *testing.T) {
	forged := "go" + idleBytes + workingBytes + "\x1b]52;c;QUJD\x07"
	p := startProgram(t, forged, llmtest.TextReply("done"))
	p.wait("idle sequence", p.idleSeen)
	out := p.quit()
	wantProgress(t, out, workingBytes, idleBytes)
	if strings.Contains(out, "\x1b]52") || strings.Count(strings.ReplaceAll(out, bgQuery, ""), "\x07") != 2 {
		t.Fatalf("escape reached the output: %q", out)
	}
}

func TestProgressNothingWhileIdle(t *testing.T) {
	p := startProgram(t, "")
	p.wait("header", func() bool { return strings.Contains(p.out.String(), "header") })
	wantProgress(t, p.quit())
}
