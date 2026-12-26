package agent

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

// imageProblem keeps the image tool offline: a configuration problem fails every call before any request.
const imageProblem = "image tool test problem"

func TestImageToolIsOptIn(t *testing.T) {
	home := t.TempDir()
	writeFiles(t, home, map[string]string{
		".agents/agents/painter.md": "---\ndescription: paints\ntools: read, Image\n---\nx",
		".agents/agents/plain.md":   "---\ndescription: plain\n---\nx",
	})
	cat := Load(testConfig(t, "http://127.0.0.1"), home, t.TempDir())
	if len(cat.Warnings) != 0 {
		t.Fatalf("warnings: %v", cat.Warnings)
	}
	if got := cat.Agents["painter"].Tools; fmt.Sprint(got) != "[read outline image]" {
		t.Fatalf("painter tools %v", got)
	}
	for _, name := range []string{"plain", DefaultName} {
		if got := cat.Agents[name].Tools; slices.Contains(got, tool.ImageName) || fmt.Sprint(got) != fmt.Sprint(baseTools) {
			t.Fatalf("%s tools %v", name, got)
		}
	}
}

func imageHarness(t *testing.T, listed bool, script ...llmtest.Handler) *harness {
	t.Helper()
	h := newHarness(t, 10, script...)
	h.params.Tools = tool.NewRegistry(tool.Generate{Cwd: h.dir, Problem: imageProblem}, h.probe)
	h.params.Definition.Tools = []string{probeName}
	if listed {
		h.params.Definition.Tools = append(h.params.Definition.Tools, tool.ImageName)
	}
	return h
}

func TestUnlistedImageCallRejected(t *testing.T) {
	h := imageHarness(t, false,
		llmtest.ToolReply(llmtest.Call("c1", tool.ImageName, `{"prompt":"p","path":"a.png"}`)),
		llmtest.TextReply("ok"),
	)
	if _, err := h.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	reqs := h.srv.Requests()
	if hasTool(reqs[0], tool.ImageName) {
		t.Fatal("image offered to an agent that did not list it")
	}
	if msg := toolMessages(t, reqs[1])[0].Content; !strings.Contains(msg, "not available to this agent") {
		t.Fatalf("tool message %q", msg)
	}
}

func TestImageBatchRunsSequentially(t *testing.T) {
	h := imageHarness(t, true,
		llmtest.ToolReply(
			probeCall("c1", "first", 100),
			llmtest.Call("c2", tool.ImageName, `{"prompt":"p","path":"a.png"}`),
			probeCall("c3", "third", 0),
		),
		llmtest.TextReply("ok"),
	)
	if _, err := h.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	reqs := h.srv.Requests()
	if !hasTool(reqs[0], tool.ImageName) {
		t.Fatal("image not offered to an agent that listed it")
	}
	if h.probe.peak != 1 || fmt.Sprint(h.probe.finished) != "[first third]" {
		t.Fatalf("peak %d order %v", h.probe.peak, h.probe.finished)
	}
	if msg := toolMessages(t, reqs[1])[1].Content; !strings.Contains(msg, imageProblem) {
		t.Fatalf("image tool message %q", msg)
	}
}
