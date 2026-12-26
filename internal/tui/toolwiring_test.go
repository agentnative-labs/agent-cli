package tui

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
)

// dirsParams sets the working directory and a loader that only carries the home directory.
func dirsParams(p *agent.RunParams) {
	p.Cwd = testCwd
	p.Loader = &agent.Loader{Home: testHome}
}

// A model must shorten against params.Cwd and the loader home for primary, subagent and replayed
// tool lines alike; without the SetDirs call in newModel every line below stays absolute.
func TestModelShortensToolLinesAgainstItsDirectories(t *testing.T) {
	h := newHarnessTweaked(t, Options{}, nil, dirsParams)
	h.m.running, h.m.cancel = true, func() {}
	h.m.reducer.StartTurn()
	sink := h.m.params.Sink
	finish := func(run, parent, name, id, tool, summary string) {
		sink(event(run, parent, name, agent.EventToolStarted, call(id, tool, summary)))
		sink(event(run, parent, name, agent.EventToolFinished, call(id, tool, summary), took(time.Millisecond, false)))
	}
	sink(event("p", "", testAgent, agent.EventRunStarted))
	finish("p", "", testAgent, "c1", "read", testCwd+"/internal/a.go")
	sink(event("a", "p", "explorer", agent.EventRunStarted))
	finish("a", "p", "explorer", "c2", "read", testHome+"/notes.md")
	finish("a", "p", "explorer", "c3", "bash", "cd "+testCwd+" && make")
	h.send(tickMsg{turn: h.m.turn})

	h.wantPrinted("read      internal/a.go")
	log, _ := h.m.reducer.find("a").log.tail(activityLogMax)
	if got, want := plainAll(log), []string{"  read      ~/notes.md", "  bash      make"}; !slices.Equal(got, want) {
		t.Fatalf("activity log %q, want %q", got, want)
	}
}

func TestReplayShortensStoredToolCalls(t *testing.T) {
	conv := &agent.Conversation{Messages: []llm.Message{
		userMsg("look"),
		assistantMsg("", llmtest.Call("c1", "read", `{"path":"`+testCwd+`/x.go"}`)),
		toolMsg("c1"),
	}}
	h := newHarnessTweaked(t, Options{}, conv, dirsParams)
	h.firstSize(replayWidth)
	if got := strings.Join(replayed(h, Options{}), "\n"); !strings.Contains(got, "read      x.go") || strings.Contains(got, testCwd) {
		t.Fatalf("replay %q", got)
	}
}
