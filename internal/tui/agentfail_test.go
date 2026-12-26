package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/agent"
)

const agentToolLinePrefix = "agent     "

func withCallID(id string) func(*agent.Event) { return func(e *agent.Event) { e.CallID = id } }

// toolLines are the committed lines of the primary's agent tool, with the error marker kept.
func toolLines(s *script) []string {
	var out []string
	for _, l := range plainAll(s.lines) {
		if strings.HasPrefix(l, agentToolLinePrefix) {
			out = append(out, l)
		}
	}
	return out
}

func finishLines(s *script) []string {
	var out []string
	for _, l := range plainAll(s.lines) {
		if strings.HasPrefix(l, markerDone) || strings.HasPrefix(l, markerFailed) {
			out = append(out, l)
		}
	}
	return out
}

func TestAgentCallThatStartsNoRunPrintsOneErrorLine(t *testing.T) {
	for _, kind := range []string{
		"invalid arguments", "agent is not callable", "model is not a configured alias",
		"subagent depth limit reached", "tool is not available", "cancelled",
	} {
		t.Run(kind, func(t *testing.T) {
			s := newScript(t)
			s.emit(runP, agent.EventRunStarted)
			s.emit(runP, agent.EventToolStarted, call("c1", "agent", kind))
			s.emit(runP, agent.EventToolFinished, call("c1", "agent", kind), took(time.Second, true))
			want := agentToolLinePrefix + kind + "  1.0s (error)"
			if got := toolLines(s); len(got) != 1 || got[0] != want {
				t.Fatalf("lines %q, want [%q]", got, want)
			}
			if got := finishLines(s); len(got) != 0 {
				t.Fatalf("unexpected finish lines %q", got)
			}
		})
	}
}

func TestAgentCallThatRanPrintsOnlyTheFinishLine(t *testing.T) {
	for _, failed := range []bool{false, true} {
		s := newScript(t)
		s.emit(runP, agent.EventToolStarted, call("c1", "agent", "explorer: scan"))
		s.emit(runA, agent.EventRunStarted, label("scan"), withCallID("c1"))
		s.emit(runA, agent.EventRunFinished, took(time.Second, failed))
		s.emit(runP, agent.EventToolFinished, call("c1", "agent", "explorer: scan"), took(time.Second, failed))
		if got := toolLines(s); len(got) != 0 {
			t.Fatalf("failed=%v: tool line printed: %q", failed, got)
		}
		got := finishLines(s)
		if len(got) != 1 || strings.HasSuffix(got[0], errorMarker) != failed {
			t.Fatalf("failed=%v: finish lines %q", failed, got)
		}
	}
}

func TestParallelAgentCallsAreAttributedByCallID(t *testing.T) {
	finishA := func(s *script) {
		s.emit(runA, agent.EventRunStarted, label("a"), withCallID("c2"))
		s.emit(runA, agent.EventRunFinished, took(time.Second, false))
		s.emit(runP, agent.EventToolFinished, call("c2", "agent", "explorer: a"), took(time.Second, false))
	}
	failBeforeStart := func(s *script) {
		s.emit(runP, agent.EventToolFinished, call("c1", "agent", "bogus: x"), took(time.Millisecond, true))
	}
	failAfterStart := func(s *script) {
		s.emit(runB, agent.EventRunStarted, label("b"), withCallID("c3"))
		s.emit(runB, agent.EventRunFinished, took(time.Second, true))
		s.emit(runP, agent.EventToolFinished, call("c3", "agent", "reviewer: b"), took(time.Second, true))
	}
	orders := [][]func(*script){
		{failBeforeStart, finishA, failAfterStart},
		{finishA, failAfterStart, failBeforeStart},
		{failAfterStart, failBeforeStart, finishA},
	}
	for i, order := range orders {
		s := newScript(t)
		for _, id := range []string{"c1", "c2", "c3"} {
			s.emit(runP, agent.EventToolStarted, call(id, "agent", id))
		}
		for _, step := range order {
			step(s)
		}
		if got := toolLines(s); len(got) != 1 || !strings.HasPrefix(got[0], agentToolLinePrefix+"bogus: x") || !strings.HasSuffix(got[0], errorMarker) {
			t.Fatalf("order %d: tool lines %q", i, got)
		}
		if got := finishLines(s); len(got) != 2 {
			t.Fatalf("order %d: finish lines %q", i, got)
		}
	}
}

func TestCallIDsAreForgottenAtTurnStart(t *testing.T) {
	s := newScript(t)
	s.emit(runA, agent.EventRunStarted, withCallID("c1"))
	s.r.StartTurn()
	s.emit(runP, agent.EventToolFinished, call("c1", "agent", "x"), took(time.Second, true))
	if got := toolLines(s); len(got) != 1 {
		t.Fatalf("tool lines %q", got)
	}
}
