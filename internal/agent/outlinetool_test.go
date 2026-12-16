package agent

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/semiherdogan/agent-cli/internal/llmtest"
	"github.com/semiherdogan/agent-cli/internal/tool"
)

func TestOutlineToolIsDefaultAndListable(t *testing.T) {
	home := t.TempDir()
	writeFiles(t, home, map[string]string{
		".agents/agents/mapper.md": "---\ndescription: maps\ntools: read, Outline\n---\nx",
		".agents/agents/plain.md":  "---\ndescription: plain\n---\nx",
	})
	cat := Load(testConfig(t, "http://127.0.0.1"), home, t.TempDir())
	if len(cat.Warnings) != 0 {
		t.Fatalf("warnings: %v", cat.Warnings)
	}
	if got := cat.Agents["mapper"].Tools; fmt.Sprint(got) != "[read outline]" {
		t.Fatalf("mapper tools %v", got)
	}
	for _, name := range []string{"plain", DefaultName} {
		if got := cat.Agents[name].Tools; !slices.Contains(got, tool.OutlineName) {
			t.Fatalf("%s tools %v", name, got)
		}
	}
}

func TestOutlineIsConcurrentOnBridge(t *testing.T) {
	if !slices.Contains(concurrentTools, tool.OutlineName) {
		t.Fatalf("concurrentTools %v", concurrentTools)
	}
}

// meeting returns only after both calls are inside it, which happens only when they run concurrently.
type meeting struct {
	mu      sync.Mutex
	arrived int
	both    chan struct{}
}

func (m *meeting) Name() string        { return tool.OutlineName }
func (m *meeting) Description() string { return "meeting" }
func (m *meeting) Schema() tool.Schema {
	return tool.Schema{Properties: map[string]tool.Property{tool.ArgPath: {Type: tool.TypeString}}}
}
func (m *meeting) Run(context.Context, tool.Call) tool.Result {
	m.mu.Lock()
	m.arrived++
	if m.arrived == 2 {
		close(m.both)
	}
	m.mu.Unlock()
	select {
	case <-m.both:
		return tool.Result{Text: "met"}
	case <-time.After(5 * time.Second):
		return tool.Result{Text: "alone", IsError: true}
	}
}

func TestOutlineBatchRunsConcurrently(t *testing.T) {
	args := `{"path":"a.go"}`
	h := newHarness(t, 10,
		llmtest.ToolReply(llmtest.Call("c1", tool.OutlineName, args), llmtest.Call("c2", tool.OutlineName, args)),
		llmtest.TextReply("ok"),
	)
	h.params.Definition.Tools = []string{tool.OutlineName}
	h.params.Tools = tool.NewRegistry(&meeting{both: make(chan struct{})})
	if _, err := h.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, m := range toolMessages(t, h.srv.Requests()[1]) {
		if m.Content != "met" {
			t.Fatalf("tool message %q", m.Content)
		}
	}
}
