package agent

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

func TestWebFetchToolIsOptIn(t *testing.T) {
	home := t.TempDir()
	writeFiles(t, home, map[string]string{
		".agents/agents/reader.md": "---\ndescription: reads the web\ntools: read, WebFetch\n---\nx",
		".agents/agents/plain.md":  "---\ndescription: plain\n---\nx",
	})
	cat := Load(testConfig(t, "http://127.0.0.1"), home, t.TempDir())
	if len(cat.Warnings) != 0 {
		t.Fatalf("warnings: %v", cat.Warnings)
	}
	if got := cat.Agents["reader"].Tools; fmt.Sprint(got) != "[read outline webfetch]" {
		t.Fatalf("reader tools %v", got)
	}
	for _, name := range []string{"plain", DefaultName} {
		if got := cat.Agents[name].Tools; slices.Contains(got, tool.WebFetchName) {
			t.Fatalf("%s tools %v", name, got)
		}
	}
}

func webFetchHarness(t *testing.T, listed bool, script ...llmtest.Handler) *harness {
	t.Helper()
	h := newHarness(t, 10, script...)
	h.params.Tools = tool.NewRegistry(tool.WebFetch{}, h.probe)
	h.params.Definition.Tools = []string{probeName}
	if listed {
		h.params.Definition.Tools = append(h.params.Definition.Tools, tool.WebFetchName)
	}
	return h
}

func TestUnlistedWebFetchCallRejected(t *testing.T) {
	h := webFetchHarness(t, false,
		llmtest.ToolReply(llmtest.Call("c1", tool.WebFetchName, `{"url":"http://127.0.0.1:1/"}`)),
		llmtest.TextReply("ok"),
	)
	if _, err := h.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	reqs := h.srv.Requests()
	if hasTool(reqs[0], tool.WebFetchName) {
		t.Fatal("webfetch offered to an agent that did not list it")
	}
	if msg := toolMessages(t, reqs[1])[0].Content; !strings.Contains(msg, "not available to this agent") {
		t.Fatalf("tool message %q", msg)
	}
}

// Each page request waits until both have arrived, which happens only when the calls run concurrently.
func TestWebFetchBatchRunsConcurrently(t *testing.T) {
	var arrived, released atomic.Int32
	both := make(chan struct{})
	var once sync.Once
	pages := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if arrived.Add(1) == 2 {
			once.Do(func() { close(both) })
		}
		select {
		case <-both:
			released.Add(1)
		case <-time.After(5 * time.Second):
		}
		w.Header().Set("Content-Type", "text/plain")
		_, _ = fmt.Fprint(w, "page text")
	}))
	t.Cleanup(pages.Close)
	args := fmt.Sprintf(`{"url":%q}`, pages.URL)
	h := webFetchHarness(t, true,
		llmtest.ToolReply(llmtest.Call("c1", tool.WebFetchName, args), llmtest.Call("c2", tool.WebFetchName, args)),
		llmtest.TextReply("ok"),
	)
	if _, err := h.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if released.Load() != 2 {
		t.Fatalf("%d of 2 requests overlapped", released.Load())
	}
	for _, m := range toolMessages(t, h.srv.Requests()[1]) {
		if !strings.Contains(m.Content, "page text") {
			t.Fatalf("tool message %q", m.Content)
		}
	}
}

func TestWebFetchIsConcurrentOnBridge(t *testing.T) {
	if !slices.Contains(concurrentTools, tool.WebFetchName) {
		t.Fatalf("concurrentTools %v", concurrentTools)
	}
}
