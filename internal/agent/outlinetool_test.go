package agent

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/claudecodetest"
	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/tool"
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

// outlineTools loads agents with the given tools lines and returns their final tool lists.
func outlineTools(t *testing.T, lines map[string]string) map[string][]string {
	t.Helper()
	home := t.TempDir()
	files := map[string]string{}
	for name, tools := range lines {
		files[".agents/agents/"+name+".md"] = "---\ndescription: d\ntools: " + tools + "\n---\nx"
	}
	writeFiles(t, home, files)
	cat := Load(testConfig(t, "http://127.0.0.1"), home, t.TempDir())
	if len(cat.Warnings) != 0 {
		t.Fatalf("warnings: %v", cat.Warnings)
	}
	out := map[string][]string{}
	for name := range lines {
		out[name] = cat.Agents[name].Tools
	}
	return out
}

func TestOutlineComesWithRead(t *testing.T) {
	got := outlineTools(t, map[string]string{
		"implicit": "[read, bash]", "none": "[bash]", "explicit": "[bash, outline]", "both": "[read, outline]", "dup": "[outline, read, Read]",
	})
	want := map[string]string{
		"implicit": "[read outline bash]", "none": "[bash]", "explicit": "[bash outline]", "both": "[read outline]", "dup": "[outline read]",
	}
	for name, w := range want {
		if fmt.Sprint(got[name]) != w {
			t.Errorf("%s tools %v, want %s", name, got[name], w)
		}
	}
}

func TestImpliedOutlineIsAllowedAndOffered(t *testing.T) {
	tools := outlineTools(t, map[string]string{"reader": "[read, bash]", "shell": "[bash]"})
	for name, offered := range map[string]bool{"reader": true, "shell": false} {
		h := newHarness(t, 10,
			llmtest.ToolReply(llmtest.Call("c1", tool.OutlineName, `{"path":"missing.go"}`)),
			llmtest.TextReply("ok"),
		)
		h.params.Definition.Tools = tools[name]
		if _, err := h.run(context.Background()); err != nil {
			t.Fatal(err)
		}
		reqs := h.srv.Requests()
		gotOffered := slices.ContainsFunc(reqs[0].Tools, func(d llm.ToolDef) bool { return d.Function.Name == tool.OutlineName })
		refused := strings.Contains(toolMessages(t, reqs[1])[0].Content, "not available")
		if gotOffered != offered || refused == offered {
			t.Errorf("%s: offered %v refused %v", name, gotOffered, refused)
		}
	}
}

func TestImpliedOutlineIsOnBridge(t *testing.T) {
	h := newBridgeHarness(t, "")
	h.params.Definition.Tools = outlineTools(t, map[string]string{"reader": "[read]"})["reader"]
	h.params.Tools = tool.NewRegistry(tool.Read{Cwd: h.dir}, &tool.Outline{Cwd: h.dir})
	h.params.Prompt = script(claudecodetest.Turn{Text: "done"})
	if _, err := h.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if tools := fmt.Sprint(recordsFor(t, h, bridgedModel)[0].Tools); !strings.Contains(tools, `"name":"`+tool.OutlineName+`"`) {
		t.Fatalf("bridge tools %s", tools)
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
