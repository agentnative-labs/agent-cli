package tui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/agentnative-labs/agent-cli/internal/agent"
)

// subTool finishes one tool call of the explorer subagent.
func (s *script) subTool(name, summary string, d time.Duration, failed bool) {
	s.emit(runA, agent.EventToolFinished, call("c", name, summary), took(d, failed))
}

func (s *script) logLines() []string { return plainAll(s.detail(runA, activityLogMax)) }

func wantLog(t *testing.T, s *script, want ...string) {
	t.Helper()
	if got := s.logLines(); !slices.Equal(got, want) {
		t.Fatalf("log\n%q\nwant\n%q", got, want)
	}
}

func TestActivityLogGroupsIdenticalCalls(t *testing.T) {
	s := newScript(t)
	s.subTool("edit", "a.go", 100*time.Millisecond, false)
	s.subTool("edit", "a.go", 200*time.Millisecond, false)
	wantLog(t, s, "  edit      a.go  ×2")
	s.subTool("edit", "a.go", 800*time.Millisecond, false)
	wantLog(t, s, "  edit      a.go  1.1s  ×3")
	s.subTool("edit", "b.go", time.Second, false)
	wantLog(t, s, "  edit      a.go  1.1s  ×3", "  edit      b.go  1.0s")
}

func TestActivityLogGroupsOnDisplayedSummary(t *testing.T) {
	s := newScript(t)
	s.r.SetDirs(testCwd, testHome)
	s.subTool("read", "/w/proj/a.go", 0, false)
	s.subTool("read", "a.go", 0, false)
	wantLog(t, s, "  read      a.go  ×2")
}

func TestActivityLogDoesNotGroup(t *testing.T) {
	tests := []struct {
		name string
		mid  func(s *script)
		want []string
	}{
		{"failed between", func(s *script) { s.subTool("edit", "a.go", 0, true) },
			[]string{"  edit      a.go", "  edit      a.go (error)", "  edit      a.go"}},
		{"different summary", func(s *script) { s.subTool("edit", "b.go", 0, false) },
			[]string{"  edit      a.go", "  edit      b.go", "  edit      a.go"}},
		{"different tool", func(s *script) { s.subTool("write", "a.go", 0, false) },
			[]string{"  edit      a.go", "  write     a.go", "  edit      a.go"}},
		{"text between", func(s *script) { s.emit(runA, agent.EventTextDelta, text("hi\n")) },
			[]string{"  edit      a.go", "", "hi", "", "  edit      a.go"}},
		{"partial text between", func(s *script) { s.emit(runA, agent.EventTextDelta, text("hi")) },
			[]string{"  edit      a.go", "", "hi", "", "  edit      a.go"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := newScript(t)
			s.subTool("edit", "a.go", 0, false)
			tc.mid(s)
			s.subTool("edit", "a.go", 0, false)
			wantLog(t, s, tc.want...)
		})
	}
}

func TestActivityLogFailedCallIsNeverCounted(t *testing.T) {
	s := newScript(t)
	s.subTool("edit", "a.go", 0, true)
	s.subTool("edit", "a.go", 0, true)
	wantLog(t, s, "  edit      a.go (error)", "  edit      a.go (error)")
}

func TestActivityLogReplaceBumpsVersionOnly(t *testing.T) {
	var l activityLog
	e := toolEntry{name: "edit", summary: "a.go", count: 1}
	l.addTool(e)
	l.fence = 2
	version, lines := l.version, len(l.lines)
	l.addTool(e)
	if l.version == version || len(l.lines) != lines || l.dropped != 0 || l.fence != 2 || l.partial.Len() != 0 {
		t.Fatalf("version %d->%d, lines %d->%d, dropped %d, fence %d", version, l.version, lines, len(l.lines), l.dropped, l.fence)
	}
}

func TestActivityLogGroupsAtTheCap(t *testing.T) {
	var l activityLog
	for i := range activityLogMax {
		l.addText(fmt.Sprintf("line %d\n", i))
	}
	e := toolEntry{name: "edit", summary: "a.go", count: 1}
	l.addTool(e)
	dropped, version := l.dropped, l.version
	if len(l.lines) != activityLogMax || dropped != 2 {
		t.Fatalf("%d lines, %d dropped after the first tool line", len(l.lines), dropped)
	}
	l.addTool(e)
	if len(l.lines) != activityLogMax || l.dropped != dropped || l.version == version || !strings.HasSuffix(plain(l.lines[len(l.lines)-1]), "×2") {
		t.Fatalf("%d lines, dropped %d->%d, last %q", len(l.lines), dropped, l.dropped, l.lines[len(l.lines)-1])
	}
}

func TestActivityLogBlankLines(t *testing.T) {
	tests := []struct {
		name string
		do   func(s *script)
		want []string
	}{
		{"tools at the start", func(s *script) { s.subTool("read", "a", 0, false) },
			[]string{"  read      a"}},
		{"text at the start", func(s *script) { s.emit(runA, agent.EventTextDelta, text("\n\nhi\n")) },
			[]string{"hi"}},
		{"text then tool then text", func(s *script) {
			s.emit(runA, agent.EventTextDelta, text("one\n"))
			s.subTool("read", "a", 0, false)
			s.subTool("read", "b", 0, false)
			s.emit(runA, agent.EventTextDelta, text("two\n"))
		}, []string{"one", "", "  read      a", "  read      b", "", "two"}},
		{"model blank lines do not double", func(s *script) {
			s.emit(runA, agent.EventTextDelta, text("one\n\n"))
			s.subTool("read", "a", 0, false)
			s.emit(runA, agent.EventTextDelta, text("\n\ntwo\n"))
		}, []string{"one", "", "  read      a", "", "two"}},
		{"unfinished text before a tool", func(s *script) {
			s.emit(runA, agent.EventTextDelta, text("one"))
			s.subTool("read", "a", 0, false)
		}, []string{"one", "", "  read      a"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := newScript(t)
			tc.do(s)
			s.emit(runA, agent.EventWaiting)
			wantLog(t, s, tc.want...)
		})
	}
}

func TestActivityLogLiveTextAfterToolsHasTheGap(t *testing.T) {
	s := newScript(t)
	s.subTool("read", "a", 0, false)
	s.emit(runA, agent.EventTextDelta, text("liv"))
	if got := plainAll(s.detail(runA, 3)); !slices.Equal(got, []string{"  read      a", "", "liv"}) {
		t.Fatalf("live %q", got)
	}
	if got := plainAll(s.detail(runA, 1)); !slices.Equal(got, []string{"liv"}) {
		t.Fatalf("tail of 1 %q", got)
	}
	s.emit(runA, agent.EventTextDelta, text("e\n"))
	wantLog(t, s, "  read      a", "", "live")
}

func TestActivityLogSample(t *testing.T) {
	s := newScript(t)
	s.r.SetDirs("/w/proj", testHome)
	for range 3 {
		s.subTool("edit", "/w/proj/internal/agent/agent_test.go", 300*time.Millisecond, false)
	}
	s.subTool("write", "/w/proj/cmd/agent-cli/outline_test.go", 0, false)
	s.subTool("bash", "cd /w/proj && mise run fmt 2>&1 | tail -3; mise exec -- g...", 7500*time.Millisecond, false)
	s.emit(runA, agent.EventTextDelta, text("Now the docs edits.\n"))
	for range 3 {
		s.subTool("edit", "/w/proj/README.md", 0, false)
	}
	s.subTool("bash", "false", 1200*time.Millisecond, true)
	t.Log("\n" + strings.Join(s.logLines(), "\n"))
	wantLog(t, s,
		"  edit      internal/agent/agent_test.go  ×3",
		"  write     cmd/agent-cli/outline_test.go",
		"  bash      mise run fmt 2>&1 | tail -3; mise exec -- g...  7.5s",
		"",
		"Now the docs edits.",
		"",
		"  edit      README.md  ×3",
		"  bash      false  1.2s (error)",
	)
}

// A replaced last line must keep the tail followed, and a scrolled-up view in place.
func TestFullScreenGroupedLineKeepsFollowAndPosition(t *testing.T) {
	h := openFull(t, 80, 12)
	vp := &h.m.full.vp
	tool := func() {
		h.m.params.Sink(event(subA, "p", "explorer", agent.EventToolFinished, call("c", "edit", "a.go"), took(0, false)))
		h.send(tickMsg{turn: h.m.turn})
	}
	last := func() string { return viewLines(h)[10] }
	h.say(numbered(30)...)
	tool()
	tool()
	if !vp.AtBottom() || !strings.HasSuffix(last(), "a.go  ×2") {
		t.Fatalf("not following the replaced line: %q", last())
	}

	h.send(tea.KeyPressMsg{Code: tea.KeyPgUp})
	held := vp.YOffset()
	tool()
	if vp.YOffset() != held || vp.AtBottom() {
		t.Fatalf("offset %d after the replace, held %d", vp.YOffset(), held)
	}
	h.send(tea.KeyPressMsg{Code: tea.KeyEnd})
	if !strings.HasSuffix(last(), "a.go  ×3") {
		t.Fatalf("the held view did not get the new count: %q", last())
	}
}
