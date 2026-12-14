package tui

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/semiherdogan/agent-cli/internal/agent"
)

func (s *script) detail(run string, n int) []string {
	s.t.Helper()
	got, lines := s.r.Detail(run, n)
	if got == nil {
		s.t.Fatalf("no run %s", run)
	}
	return lines
}

func TestSubagentToolLinesStayOutOfScrollback(t *testing.T) {
	s := newScript(t)
	s.emit(runP, agent.EventRunStarted)
	s.emit(runP, agent.EventToolStarted, call("c1", "agent", "explorer: scan"))
	s.emit(runA, agent.EventRunStarted, label("scan"))
	for i := range 8 {
		id := fmt.Sprint("a", i)
		s.emit(runA, agent.EventToolStarted, call(id, "bash", "cd /x"))
		s.emit(runA, agent.EventToolFinished, call(id, "bash", "cd /x"), took(100*time.Millisecond, false))
	}
	s.emit(runA, agent.EventUsage, tokens(75_900))
	s.committed()
	s.emit(runA, agent.EventRunFinished, took(9500*time.Millisecond, false))
	s.committed("✓ explorer · scan · 9.5s · 75.9k tokens · 8 tools")
	// The finish line above replaces the primary's own line for the agent call.
	s.emit(runP, agent.EventToolFinished, call("c1", "agent", "explorer: scan"), took(10*time.Second, false))
	s.committed()
	s.emit(runP, agent.EventToolStarted, call("c2", "bash", "ls"))
	s.emit(runP, agent.EventToolFinished, call("c2", "bash", "ls"), took(time.Second, false))
	s.committed("[bash] ls 1.0s")
}

func TestSubagentFinishLineWithoutLabelAndWithOne(t *testing.T) {
	s := newScript(t)
	s.emit(runP, agent.EventRunStarted)
	s.emit(runA, agent.EventRunStarted)
	s.emit(runA, agent.EventToolStarted, call("a1", "bash", "x"))
	s.emit(runA, agent.EventToolFinished, call("a1", "bash", "x"), took(time.Second, false))
	s.emit(runA, agent.EventRunFinished, took(time.Second, false))
	s.committed("✓ explorer · 1.0s · 0 tokens · 1 tool")
}

func TestSubagentFinishLineErrorAndNesting(t *testing.T) {
	s := newScript(t)
	s.emit(runP, agent.EventRunStarted)
	s.emit(runA, agent.EventRunStarted)
	s.emit(runC, agent.EventRunStarted, label("fix it"))
	s.emit(runC, agent.EventRunFinished, took(time.Second, true))
	s.committed("  ✗ worker · fix it · 1.0s · 0 tokens · 0 tools (error)")
	s.emit(runA, agent.EventRunFinished, took(2*time.Second, false))
	s.committed("✓ explorer · 2.0s · 0 tokens · 0 tools")
}

func TestActivityLogOrderPartialAndBound(t *testing.T) {
	s := newScript(t)
	s.emit(runA, agent.EventRunStarted)
	s.emit(runA, agent.EventTextDelta, text("first\nsec"))
	s.emit(runA, agent.EventTextDelta, text("ond\nlive\x1b[31m"))
	s.emit(runA, agent.EventToolStarted, call("a1", "read", "x.go"))
	s.emit(runA, agent.EventToolFinished, call("a1", "read", "x.go"), took(300*time.Millisecond, false))
	s.emit(runA, agent.EventTextDelta, text("tail"))
	s.committed()
	want := []string{"first", "second", "live[31m", "[read] x.go 0.3s", "tail"}
	if got := plainAll(s.detail(runA, activityLogMax)); !slices.Equal(got, want) {
		t.Fatalf("log %q, want %q", got, want)
	}
	if got := plainAll(s.detail(runA, 2)); !slices.Equal(got, want[3:]) {
		t.Fatalf("tail of 2: %q", got)
	}

	for i := range 3 * activityLogMax {
		s.emit(runA, agent.EventTextDelta, text(fmt.Sprintf("line %d\n", i)))
	}
	got := s.detail(runA, 10*activityLogMax)
	if len(got) != activityLogMax || got[len(got)-1] != fmt.Sprintf("line %d", 3*activityLogMax-1) {
		t.Fatalf("%d lines, last %q", len(got), got[len(got)-1])
	}
}

func TestActivityLogLifetime(t *testing.T) {
	s := newScript(t)
	s.emit(runP, agent.EventTextDelta, text("primary text\n"))
	s.emit(runA, agent.EventTextDelta, text("kept\nflushed"))
	s.emit(runA, agent.EventRunFinished, took(time.Second, false))
	s.lines = nil
	if got := s.detail(runA, 5); !slices.Equal(got, []string{"kept", "flushed"}) {
		t.Fatalf("log after finish %q", got)
	}
	s.r.EndTurn(nil)
	if got := s.detail(runA, 5); len(got) != 2 {
		t.Fatalf("log after the turn ended %q", got)
	}
	if ids := s.r.Subagents(); !slices.Equal(ids, []string{runA}) {
		t.Fatalf("subagents %q", ids)
	}
	s.r.StartTurn()
	if run, _ := s.r.Detail(runA, 5); run != nil || len(s.r.Subagents()) != 0 {
		t.Fatal("log kept across turn start")
	}

	s.emit(runA, agent.EventTextDelta, text("again\n"))
	s.r.Reset()
	if run, _ := s.r.Detail(runA, 5); run != nil {
		t.Fatal("log kept after reset")
	}
}

func TestFinishedRunsStayInListUntilNextTurn(t *testing.T) {
	s := newScript(t)
	s.emit(runP, agent.EventRunStarted)
	s.emit(runA, agent.EventRunStarted, label("scan"))
	s.emit(runA, agent.EventUsage, tokens(1500))
	s.emit(runB, agent.EventRunStarted, label("check"))
	s.emit(runA, agent.EventRunFinished, took(2*time.Second, false))
	s.emit(runB, agent.EventRunFinished, took(3*time.Second, true))
	rows := s.r.Rows(s.clock.Now(), 0)
	if len(rows) != 3 || rows[0].done || !rows[1].done || rows[1].run != runA || rows[2].run != runB {
		t.Fatalf("rows %+v", rows)
	}
	s.status(0,
		"● main  waiting for model  0.0s  0s · 0",
		"✓ explorer  scan  2s · 1.5k",
		"✗ reviewer  check  3s · 0",
	)
}
