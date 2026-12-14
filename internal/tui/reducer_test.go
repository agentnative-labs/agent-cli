package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/semiherdogan/agent-cli/internal/agent"
	"github.com/semiherdogan/agent-cli/internal/llm"
)

type fakeClock struct{ now time.Time }

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time          { return c.now }
func (c *fakeClock) advance(d time.Duration) { c.now = c.now.Add(d) }

const (
	runP = "run-primary"
	runA = "run-a"
	runB = "run-b"
	runC = "run-c"
)

// script applies events and collects the committed lines.
type script struct {
	t     *testing.T
	r     *Reducer
	clock *fakeClock
	lines []string
}

func newScript(t *testing.T) *script {
	c := newFakeClock()
	s := &script{t: t, r: NewReducer(c.Now), clock: c}
	s.r.StartTurn()
	return s
}

// agentOf maps the run ids used in these tests to agent names and parents.
func agentOf(run string) (name, parent string) {
	switch run {
	case runA:
		return "explorer", runP
	case runB:
		return "reviewer", runP
	case runC:
		return "worker", runA
	}
	return "main", ""
}

func (s *script) emit(run string, kind agent.EventKind, mod ...func(*agent.Event)) {
	name, parent := agentOf(run)
	ev := agent.Event{Kind: kind, RunID: run, ParentRunID: parent, Agent: name}
	for _, f := range mod {
		f(&ev)
	}
	s.lines = s.r.Apply(ev, s.lines)
}

func text(s string) func(*agent.Event) { return func(e *agent.Event) { e.Text = s } }

func call(id, name, summary string) func(*agent.Event) {
	return func(e *agent.Event) { e.CallID, e.Tool, e.Summary = id, name, summary }
}

func took(d time.Duration, failed bool) func(*agent.Event) {
	return func(e *agent.Event) {
		ms := d.Milliseconds()
		e.DurationMS, e.IsError = &ms, failed
	}
}

func (s *script) status(width int, want ...string) {
	s.t.Helper()
	got := rowTexts(s.r, s.clock.Now(), width)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		s.t.Fatalf("status at width %d:\n%s\nwant:\n%s", width, strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// committed checks the lines committed since the last check.
func (s *script) committed(want ...string) {
	s.t.Helper()
	if got := plainAll(s.lines); fmt.Sprintf("%q", got) != fmt.Sprintf("%q", want) {
		s.t.Fatalf("committed %q\nwant %q", got, want)
	}
	s.lines = nil
}

func TestReducerPrimaryWithParallelSubagents(t *testing.T) {
	s := newScript(t)
	s.emit(runP, agent.EventRunStarted)
	s.emit(runP, agent.EventWaiting)
	s.clock.advance(500 * time.Millisecond)
	s.status(0, "● main  waiting for provider  0.5s  0s · 0 tokens")

	s.emit(runP, agent.EventStreamingStarted)
	s.emit(runP, agent.EventTextDelta, text("Plan:\nfirst"))
	s.emit(runP, agent.EventTextDelta, text(" step"))
	s.committed("● Plan:")
	if s.r.Tail() != "first step" {
		t.Fatalf("tail %q", s.r.Tail())
	}

	s.clock.advance(500 * time.Millisecond)
	s.emit(runP, agent.EventToolStarted, call("c1", "agent", "explorer: scan"))
	s.emit(runP, agent.EventToolStarted, call("c2", "agent", "reviewer: check"))
	s.committed("  first step")
	s.emit(runA, agent.EventRunStarted)
	s.emit(runA, agent.EventWaiting)
	s.emit(runB, agent.EventRunStarted)
	s.emit(runB, agent.EventWaiting)
	s.clock.advance(500 * time.Millisecond)
	s.emit(runA, agent.EventStreamingStarted)
	s.emit(runA, agent.EventReasoningDelta, text("hmm"))
	s.emit(runA, agent.EventTextDelta, text("subagent text is never committed\n"))
	s.emit(runA, agent.EventToolStarted, call("a1", "read", "x.go"))
	s.emit(runB, agent.EventToolStarted, call("b1", "bash", "go test ./..."))
	s.emit(runB, agent.EventToolStarted, call("b2", "read", "a.go"))
	s.committed()
	s.clock.advance(800 * time.Millisecond)
	s.status(0,
		"● main  2 tools  1.3s  2s · 0 tokens",
		"    agent: explorer: scan  1.3s",
		"    agent: reviewer: check  1.3s",
		"○ explorer  read: x.go  0.8s  1s · 0 tokens",
		"○ reviewer  2 tools  0.8s  1s · 0 tokens",
		"    bash: go test ./...  0.8s",
		"    read: a.go  0.8s",
	)
	// Too narrow for the right-aligned part, which is dropped; tool activity is cut first.
	s.status(30,
		"● main  2 tools  1.3s",
		"    agent: explorer: sca  1.3s",
		"    agent: reviewer: che  1.3s",
		"○ explorer  read: x.go  0.8s",
		"○ reviewer  2 tools  0.8s",
		"    bash: go test ./...  0.8s",
		"    read: a.go  0.8s",
	)

	s.clock.advance(63 * time.Second)
	s.emit(runB, agent.EventToolFinished, call("b1", "bash", "go test ./..."), took(63800*time.Millisecond, false))
	s.status(0,
		"● main  2 tools  1m04s  1m 5s · 0 tokens",
		"    agent: explorer: scan  1m04s",
		"    agent: reviewer: check  1m04s",
		"○ explorer  read: x.go  1m03s  1m 4s · 0 tokens",
		"○ reviewer  read: a.go  1m03s  1m 4s · 0 tokens",
	)
	s.emit(runB, agent.EventToolFinished, call("b2", "read", "a.go"), took(300*time.Millisecond, true))
	s.emit(runB, agent.EventRunFinished, took(64*time.Second, false))
	s.emit(runA, agent.EventToolFinished, call("a1", "read", "x.go"), took(800*time.Millisecond, false))
	s.emit(runA, agent.EventRunFinished, took(1500*time.Millisecond, true))
	s.emit(runP, agent.EventToolFinished, call("c1", "agent", "explorer: scan"), took(65*time.Second, false))
	s.committed(
		"",
		"reviewer finished 1m04s · 0 tokens · 2 tools",
		"explorer finished 1.5s · 0 tokens · 1 tool (error)",
		"[agent] explorer: scan 1m05s",
	)
	s.status(0,
		"● main  agent: reviewer: check  1m04s  1m 5s · 0 tokens",
		"✗ explorer  finished  1.5s  0 tokens",
		"✓ reviewer  finished  1m04s  0 tokens",
	)

	s.emit(runP, agent.EventToolFinished, call("c2", "agent", "reviewer: check"), took(65*time.Second, false))
	s.emit(runP, agent.EventWaiting)
	s.clock.advance(time.Second)
	s.emit(runP, agent.EventStreamingStarted)
	s.emit(runP, agent.EventTextDelta, text("done\n"))
	s.emit(runP, agent.EventTextDelta, text("bye"))
	s.committed("[agent] reviewer: check 1m05s", "", "● done")
	s.emit(runP, agent.EventUsage, func(e *agent.Event) { e.Usage = &llm.Usage{PromptTokens: 10, CompletionTokens: 5} })
	s.emit(runP, agent.EventRunFinished, took(66*time.Second, false))
	s.committed("  bye")
	s.status(0, "✗ explorer  finished  1.5s  0 tokens", "✓ reviewer  finished  1m04s  0 tokens")

	lines, summary := s.r.EndTurn(nil)
	if len(lines) != 0 || summary != "1m06s · 4 requests · 10 in · 5 out" {
		t.Fatalf("end lines %q summary %q", lines, summary)
	}
}

func TestReducerPrimaryActivityNeverExceedsTotal(t *testing.T) {
	s := newScript(t)
	s.clock.advance(2 * time.Second)
	s.emit(runP, agent.EventWaiting)
	s.status(0, "● main  waiting for provider  2.0s  2s · 0 tokens")
}

func TestReducerToolsStatesAndReset(t *testing.T) {
	s := newScript(t)
	s.emit(runP, agent.EventRunStarted)
	s.emit(runP, agent.EventWaiting)
	s.clock.advance(200 * time.Millisecond)
	s.status(0, "● main  waiting for provider  0.2s  0s · 0 tokens")
	s.emit(runP, agent.EventStreamingStarted)
	s.emit(runP, agent.EventReasoningDelta, text("reasoning is never shown\n"))
	s.clock.advance(300 * time.Millisecond)
	s.emit(runP, agent.EventReasoningDelta, text("more"))
	s.status(0, "● main  thinking  0.3s  0s · 0 tokens")
	s.emit(runP, agent.EventTextDelta, text("ok"))
	s.clock.advance(100 * time.Millisecond)
	s.status(0, "● main  streaming  0.1s  0s · 0 tokens")

	s.emit(runP, agent.EventToolStarted, call("t1", "bash", "sleep 1"))
	s.emit(runP, agent.EventToolStarted, call("t2", "bash", "false"))
	s.emit(runP, agent.EventToolStarted, call("t3", "read", ""))
	s.committed("● ok")
	s.clock.advance(time.Second)
	s.status(0, "● main  3 tools  1.0s  1s · 0 tokens", "    bash: sleep 1  1.0s", "    bash: false  1.0s", "    read  1.0s")
	s.emit(runP, agent.EventToolFinished, call("t2", "bash", "false"), took(time.Second, true))
	s.status(0, "● main  2 tools  1.0s  1s · 0 tokens", "    bash: sleep 1  1.0s", "    read  1.0s")
	s.emit(runP, agent.EventToolFinished, call("t1", "bash", "sleep 1"), took(time.Second, false))
	s.status(0, "● main  read  1.0s  1s · 0 tokens")
	s.committed("", "[bash] false 1.0s (error)", "[bash] sleep 1 1.0s")

	// t3 and the run never report finishing, and a subagent starts without run_started.
	s.emit(runA, agent.EventToolStarted, call("a1", "bash", "make"))
	if got := rowTexts(s.r, s.clock.Now(), 0); len(got) != 2 {
		t.Fatalf("status %q", got)
	}
	s.emit(runP, agent.EventTextDelta, text("partial"))
	lines, summary := s.r.EndTurn(errors.New("boom"))
	if fmt.Sprintf("%q", plainAll(lines)) != `["" "● partial" "error: boom"]` || summary != "1.6s" {
		t.Fatalf("end lines %q summary %q", lines, summary)
	}
	s.status(0)
	if s.r.Tail() != "" {
		t.Fatalf("tail %q", s.r.Tail())
	}
}

func (s *script) usage(run string, prompt, completion int) {
	s.emit(run, agent.EventUsage, func(e *agent.Event) {
		e.Usage = &llm.Usage{PromptTokens: prompt, CompletionTokens: completion}
	})
}

func (s *script) summary(err error) string {
	s.t.Helper()
	_, summary := s.r.EndTurn(err)
	return summary
}

func TestTurnSummarySingleRequest(t *testing.T) {
	s := newScript(t)
	s.emit(runP, agent.EventWaiting)
	s.usage(runP, 6312, 16)
	s.clock.advance(1800 * time.Millisecond)
	if got := s.summary(nil); got != "1.8s · 6.3k in · 16 out" {
		t.Fatalf("summary %q", got)
	}
}

func TestTurnSummaryMultiAgentSumsAndMeter(t *testing.T) {
	s := newScript(t)
	s.emit(runP, agent.EventWaiting)
	s.usage(runP, 1000, 100)
	s.emit(runA, agent.EventWaiting)
	s.usage(runA, 20000, 500)
	s.emit(runB, agent.EventWaiting)
	s.usage(runB, 15000, 500)
	s.emit(runP, agent.EventWaiting)
	s.usage(runP, 2400, 100)
	s.clock.advance(42 * time.Second)
	if got := s.summary(nil); got != "42.0s · 4 requests · 38.4k in · 1.2k out" {
		t.Fatalf("summary %q", got)
	}
	if got, _ := contextMeter(s.r.meter); got != "ctx 2.5k" {
		t.Fatalf("meter %q", got)
	}
}

func TestTurnSummaryWithoutUsage(t *testing.T) {
	s := newScript(t)
	s.emit(runP, agent.EventWaiting)
	s.clock.advance(time.Second)
	if got := s.summary(nil); got != "1.0s" {
		t.Fatalf("one request %q", got)
	}
	s.r.StartTurn()
	s.emit(runP, agent.EventWaiting)
	s.emit(runP, agent.EventWaiting)
	if got := s.summary(nil); got != "0.0s · 2 requests" {
		t.Fatalf("two requests %q", got)
	}
}

func TestTurnSummaryResetsAndKeepsPartialOnCancel(t *testing.T) {
	s := newScript(t)
	s.emit(runP, agent.EventWaiting)
	s.usage(runP, 5000, 50)
	s.summary(nil)

	s.r.StartTurn()
	s.emit(runP, agent.EventWaiting)
	s.usage(runP, 700, 7)
	s.emit(runP, agent.EventWaiting)
	if got := s.summary(context.Canceled); got != "0.0s · 2 requests · 700 in · 7 out" {
		t.Fatalf("summary %q", got)
	}
}

func TestFormatDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{
		0:                              "0.0s",
		-time.Second:                   "0.0s",
		800 * time.Millisecond:         "0.8s",
		59960 * time.Millisecond:       "59.9s",
		time.Minute:                    "1m00s",
		64 * time.Second:               "1m04s",
		61*time.Minute + 5*time.Second: "61m05s",
	} {
		if got := formatDuration(d); got != want {
			t.Errorf("formatDuration(%s) = %q, want %q", d, got, want)
		}
	}
	if w := lipgloss.Width(fitWidth(5, "abcdefgh")); w != 5 {
		t.Errorf("truncated width %d", w)
	}
}
