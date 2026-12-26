package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"syscall"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

const (
	altScreenOn  = ansi.SetModeAltScreenSaveCursor
	altScreenOff = ansi.ResetModeAltScreenSaveCursor
	mouseOn      = ansi.SetModeMouseButtonEvent
	mouseOff     = ansi.ResetModeMouseButtonEvent

	keyDownRaw  = "\x1b[B"
	keyEnterRaw = "\r"
	keyEscRaw   = "\x1b"
	finalText   = "all done"
)

var subagentOptions = Options{Header: []string{"header"}, Prompt: "go"}

// subagentTweak makes the agent tool call a subagent that uses the slow tool.
func subagentTweak(rp *agent.RunParams) {
	sub := agent.Definition{Name: "sub", Description: "helper", Prompt: "sub prompt", Tools: []string{slowName}}
	rp.Definition.Callable = []string{sub.Name}
	rp.Catalog = &agent.Catalog{Agents: map[string]agent.Definition{sub.Name: sub}}
}

func subagentScript() []llmtest.Handler {
	delegate := llmtest.ToolReply(llmtest.Call("a1", tool.AgentName, `{"agent":"sub","prompt":"do it"}`))
	return []llmtest.Handler{delegate, slowCall("s1"), llmtest.TextReply("sub done"), llmtest.TextReply(finalText)}
}

// startSubagentProgram runs the real program on a turn whose subagent waits in the slow tool until released.
func startSubagentProgram(t *testing.T) *program {
	t.Helper()
	return startProgramFor(t, subagentOptions, nil, subagentTweak, subagentScript()...)
}

// startSubagentModel is startSubagentProgram with the model and the program at hand, so a test can send
// messages at a chosen moment, and with every print command taking printDelay before its message is
// sent. It builds the program as Run does.
func startSubagentModel(t *testing.T, printDelay time.Duration) (*program, *Model, *tea.Program) {
	t.Helper()
	p, params, in := newProgramParams(t, nil, subagentTweak, subagentScript()...)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	m := newModel(ctx, params, subagentOptions, time.Now)
	m.print = func(s string) tea.Cmd {
		return func() tea.Msg {
			time.Sleep(printDelay)
			return tea.Println(s)()
		}
	}
	tp := m.program(in, p.out)
	go func() {
		_, err := tp.Run()
		p.done <- errors.Join(err, m.shutdown())
	}()
	return p, m, tp
}

// viewSubagent opens the full-screen view of the running subagent. A pipe has no terminal size, so
// nothing of the live area is drawn to wait for; down and enter are repeated until the view opens, which
// is harmless before the subagent row exists (the input ignores both) and after (the view ignores enter).
func (p *program) viewSubagent() {
	p.t.Helper()
	<-p.slow.started
	p.wait("alternate screen", func() bool {
		if strings.Contains(p.out.String(), altScreenOn) {
			return true
		}
		p.send(keyDownRaw + keyEnterRaw)
		return false
	})
}

// finishTurnInView lets the subagent and the turn end while the view is shown.
func (p *program) finishTurnInView() {
	p.t.Helper()
	close(p.slow.release)
	p.wait("idle sequence", p.idleSeen)
	if out := p.out.String(); strings.Contains(out, altScreenOff) || strings.Contains(out, finalText) {
		p.t.Fatalf("left the view or printed while shown: %q", out)
	}
}

// wantHeldAfterExit checks the order on the wire: mouse and alternate screen on, then off, then the held lines.
func wantHeldAfterExit(t *testing.T, out string) {
	t.Helper()
	on, off := strings.Index(out, altScreenOn), strings.Index(out, altScreenOff)
	mon, moff := strings.Index(out, mouseOn), strings.Index(out, mouseOff)
	held := strings.Index(out, finalText)
	if on < 0 || mon < 0 || off < on || moff < mon || held < off || held < moff {
		t.Fatalf("alt on %d off %d, mouse on %d off %d, held lines at %d in %q", on, off, mon, moff, held, out)
	}
	if n := strings.Count(out, finalText); n != 1 {
		t.Fatalf("held text written %d times", n)
	}
}

func TestFullScreenOnTheWire(t *testing.T) {
	for name, key := range map[string]string{"ctrl+c": keyCtrlCRaw, "esc": keyEscRaw} {
		t.Run(name, func(t *testing.T) {
			p := startSubagentProgram(t)
			p.viewSubagent()
			p.finishTurnInView()
			p.send(key)
			p.wait("held lines", func() bool { return strings.Contains(p.out.String(), finalText) })
			out := p.quit()
			wantHeldAfterExit(t, out)
			wantProgress(t, out, workingBytes, idleBytes)
		})
	}
}

// interrupt sends SIGINT, which the running program takes as an interrupt message, and returns Run's error.
func (p *program) interrupt() error {
	p.t.Helper()
	if err := syscall.Kill(syscall.Getpid(), syscall.SIGINT); err != nil {
		p.t.Fatal(err)
	}
	select {
	case err := <-p.done:
		return err
	case <-time.After(waitTimeout):
		p.t.Fatalf("program did not exit; output %q", p.out.String())
	}
	return nil
}

func TestFullScreenInterruptPrintsHeldLines(t *testing.T) {
	inline := startProgram(t, "")
	inline.wait("header", func() bool { return strings.Contains(inline.out.String(), "header") })
	want := inline.interrupt()
	if !errors.Is(want, tea.ErrInterrupted) {
		t.Fatalf("inline interrupt returned %v", want)
	}

	p := startSubagentProgram(t)
	p.viewSubagent()
	p.finishTurnInView()
	if got := p.interrupt(); !errors.Is(got, tea.ErrInterrupted) || got.Error() != want.Error() {
		t.Fatalf("interrupt in the view returned %v, outside %v", got, want)
	}
	out := p.out.String()
	wantHeldAfterExit(t, out)
	wantProgress(t, out, workingBytes, idleBytes)
}

const (
	raceRounds = 30
	earlyMark  = "early "
	// printDelay widens the window between a print command and its message beyond a renderer frame,
	// so an alternate screen entered too early is drawn before the line arrives.
	printDelay = 40 * time.Millisecond
)

func earlyLine(i int) string { return fmt.Sprintf("%s%d.", earlyMark, i) }

// A print command reaches the event loop two goroutine hops after the tick that made it, so an enter
// sent right after the tick is handled first; the line must still land in the scrollback, not in
// the alternate screen.
func TestFullScreenWaitsForPrintsInFlight(t *testing.T) {
	p, m, tp := startSubagentModel(t, printDelay)
	p.viewSubagent()
	// Through the input like the keys before it, so none of those arrives after the view is left.
	p.send(keyCtrlCRaw)
	p.wait("leaving", func() bool { return strings.Count(p.out.String(), altScreenOff) == 1 })
	// The subagent's tool started after the turn, so reading the turn here does not race.
	turn := m.turn
	for i := range raceRounds {
		m.events.push(agent.Event{Kind: agent.EventWarning, Text: earlyLine(i)})
		tp.Send(tickMsg{turn: turn})
		tp.Send(keyEnterMsg)
		p.wait("view and line", func() bool {
			out := p.out.String()
			return strings.Count(out, altScreenOn) == i+2 && strings.Contains(out, earlyLine(i))
		})
		tp.Send(keyEscMsg)
		p.wait("leaving", func() bool { return strings.Count(p.out.String(), altScreenOff) == i+2 })
	}
	close(p.slow.release)
	p.wait("idle sequence", p.idleSeen)
	out := p.quit()
	for rest := out; ; {
		on := strings.Index(rest, altScreenOn)
		if on < 0 {
			break
		}
		off := strings.Index(rest[on:], altScreenOff)
		if off < 0 {
			t.Fatalf("alternate screen not left in %q", rest[on:])
		}
		if shown := rest[on : on+off]; strings.Contains(shown, earlyMark) {
			t.Fatalf("a line printed before entering landed in the alternate screen: %q", shown)
		}
		rest = rest[on+off:]
	}
	for i := range raceRounds {
		if n := strings.Count(out, earlyLine(i)); n != 1 {
			t.Fatalf("%q written %d times", earlyLine(i), n)
		}
	}
}

func TestFullScreenQuitSignalsLeaveTheViewFirst(t *testing.T) {
	for name, sig := range map[string]syscall.Signal{"SIGHUP": syscall.SIGHUP, "SIGTERM": syscall.SIGTERM} {
		t.Run(name, func(t *testing.T) {
			p := startSubagentProgram(t)
			p.viewSubagent()
			p.finishTurnInView()
			if err := syscall.Kill(syscall.Getpid(), sig); err != nil {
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
			out := p.out.String()
			wantHeldAfterExit(t, out)
			wantProgress(t, out, workingBytes, idleBytes)
		})
	}
}
