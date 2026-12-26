package agent

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

const implementer = "implementer"

// writeAtomic replaces a file the way editors do, so a concurrent reader never sees
// half of it. It reports with Errorf because it also runs on server goroutines.
func writeAtomic(t *testing.T, path, content string) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Error(err)
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o644); err != nil {
		t.Error(err)
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Error(err)
	}
}

type reloadHarness struct {
	*harness
	t          *testing.T
	configPath string
}

// newReloadHarness gives the harness a loader over a config file, an empty home and
// its directory as the project; the primary agent is the embedded default.
func newReloadHarness(t *testing.T) *reloadHarness {
	t.Helper()
	h := &reloadHarness{harness: newHarness(t, 10), t: t, configPath: filepath.Join(t.TempDir(), "config.yaml")}
	h.writeConfig("fake/model-x", "")
	h.params.Loader = &Loader{ConfigPath: h.configPath, Home: t.TempDir(), Cwd: h.dir}
	h.params.Definition = Definition{Name: DefaultName}
	return h
}

func (h *reloadHarness) writeConfig(defaultModel, models string) {
	writeAtomic(h.t, h.configPath, fmt.Sprintf("default_model: %s\nproviders:\n  fake:\n    base_url: %s\nmodels:\n  none: fake/none\n%s", defaultModel, h.srv.URL, models))
}

func (h *reloadHarness) writeAgent(name, content string) {
	writeAtomic(h.t, filepath.Join(h.dir, ".agents", "agents", name+".md"), content)
}

func (h *reloadHarness) warnings() []string {
	var out []string
	for _, ev := range h.eventsCopy() {
		if ev.Kind == EventWarning {
			out = append(out, ev.Text)
		}
	}
	return out
}

func (h *reloadHarness) mustRun(prompt string) {
	h.t.Helper()
	h.params.Prompt = prompt
	if _, err := h.run(context.Background()); err != nil {
		h.t.Fatal(err)
	}
}

func editThen(edit func(), next llmtest.Handler) llmtest.Handler {
	return func(w http.ResponseWriter, r *http.Request) {
		edit()
		next(w, r)
	}
}

func TestReloadBetweenSubagentCallsInOneTurn(t *testing.T) {
	const agentFile = "---\ndescription: implements\nmodel: %s\ntools: read\n---\nimplement it"
	cases := []struct {
		name, alias string
		edit        func(h *reloadHarness)
	}{
		{"alias retargeted in config", "a", func(h *reloadHarness) { h.writeConfig("fake/model-x", "  a: fake/model-new\n") }},
		{"model edited in agent file", "", func(h *reloadHarness) { h.writeAgent(implementer, fmt.Sprintf(agentFile, "fake/model-new")) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newReloadHarness(t)
			h.writeConfig("fake/model-x", "  a: fake/model-old\n")
			h.writeAgent(implementer, fmt.Sprintf(agentFile, "fake/model-old"))
			h.srv.Route(llmtest.ByModel("model-old"), editThen(func() { tc.edit(h) }, llmtest.TextReply("old")))
			h.srv.Route(llmtest.ByModel("model-new"), llmtest.TextReply("new"))
			h.srv.Enqueue(
				llmtest.ToolReply(agentCall("c1", implementer, "first", tc.alias)),
				llmtest.ToolReply(agentCall("c2", implementer, "second", tc.alias)),
				llmtest.TextReply("done"),
			)
			h.mustRun("delegate twice")
			var models []string
			for _, r := range h.srv.Requests() {
				if r.Model != "model-x" {
					models = append(models, r.Model)
				}
			}
			if fmt.Sprint(models) != "[model-old model-new]" {
				t.Fatalf("subagent models %v", models)
			}
		})
	}
}

func TestReloadPrimaryDefinition(t *testing.T) {
	h := newReloadHarness(t)
	h.params.Definition = Definition{Name: "tester"}
	h.writeAgent("tester", "---\ntools: read\n---\nfirst body")
	h.srv.Enqueue(llmtest.TextReply("one"), llmtest.TextReply("two"), llmtest.TextReply("three"))
	h.mustRun("one")
	h.writeAgent("tester", "---\ntools: read\n---\nsecond body")
	h.mustRun("two")
	sys := h.srv.Requests()[1].Messages[0]
	if sys.Role != llm.RoleSystem || !strings.HasPrefix(sys.Content, "second body") || strings.Contains(fmt.Sprint(h.srv.Requests()[1].Messages), "first body") {
		t.Fatalf("system message of the second run %q", sys.Content)
	}

	if err := os.Remove(filepath.Join(h.dir, ".agents", "agents", "tester.md")); err != nil {
		t.Fatal(err)
	}
	h.params.Prompt = "three"
	if _, err := h.run(context.Background()); err == nil || !strings.Contains(err.Error(), `agent "tester" not found`) {
		t.Fatalf("err %v", err)
	}
	if n := len(h.srv.Requests()); n != 2 {
		t.Fatalf("a run without a definition sent a request: %d", n)
	}
	h.writeAgent("tester", "---\ntools: read\n---\nthird body")
	h.mustRun("three again")
	assertHistory(t, h.params.Conversation.Messages)
}

func TestReloadInvalidConfigKeepsLastGood(t *testing.T) {
	h := newReloadHarness(t)
	h.writeAgent("broken", "---\ntools: [teleport]\n---\nx")
	for range 6 {
		h.srv.Enqueue(llmtest.TextReply("ok"))
	}
	h.mustRun("first")
	if w := h.warnings(); len(w) != 1 || !strings.Contains(w[0], "teleport") {
		t.Fatalf("warnings after the first run %q", w)
	}
	writeAtomic(t, h.configPath, "default_model: [\n")
	for i := range 3 {
		h.mustRun(fmt.Sprint("broken ", i))
	}
	if w := h.warnings(); len(w) != 2 || !strings.Contains(w[1], "reload failed") {
		t.Fatalf("want one teleport and one reload warning, got %q", w)
	}
	h.writeConfig("fake/model-y", "")
	h.mustRun("fixed")
	h.writeConfig("[", "")
	h.mustRun("broken again")
	reqs := h.srv.Requests()
	if reqs[3].Model != "model-x" || reqs[4].Model != "model-y" || reqs[5].Model != "model-y" {
		t.Fatalf("models %s %s %s", reqs[3].Model, reqs[4].Model, reqs[5].Model)
	}
	if w := h.warnings(); len(w) != 3 || !strings.Contains(w[2], "reload failed") {
		t.Fatalf("a fixed config must clear the condition; warnings %q", w)
	}

	fresh := &Loader{ConfigPath: h.configPath, Cwd: h.dir}
	if _, _, err := fresh.Load(); err == nil {
		t.Fatal("a loader without a good snapshot accepted an invalid config")
	}
}

func TestReloadModelFlagStays(t *testing.T) {
	h := newReloadHarness(t)
	h.params.Model = "fake/model-cli"
	h.srv.Enqueue(llmtest.TextReply("one"), llmtest.TextReply("two"))
	h.mustRun("one")
	h.writeConfig("fake/model-y", "")
	h.mustRun("two")
	for _, r := range h.srv.Requests() {
		if r.Model != "model-cli" {
			t.Fatalf("model %s", r.Model)
		}
	}
}

// TestReloadConcurrentSubagents flips the config while two subagents start together;
// each run must use one snapshot for all of its requests.
func TestReloadConcurrentSubagents(t *testing.T) {
	h := newReloadHarness(t)
	for _, name := range []string{"alpha", "beta"} {
		h.writeAgent(name, "---\ndescription: helps\nmodel: sub\ntools: read\n---\n"+name)
	}
	h.writeConfig("fake/model-x", "  sub: fake/model-1\n")
	isSub := func(last string) llmtest.Match {
		return func(r llmtest.Request) bool {
			return strings.HasPrefix(r.Model, "model-") && r.Model != "model-x" && r.Messages[len(r.Messages)-1].Role == last
		}
	}
	read := llmtest.ToolReply(llmtest.Call("r1", tool.ReadName, `{"path":"missing.txt"}`))
	h.srv.Route(isSub(llm.RoleUser), read, read)
	h.srv.Route(isSub(llm.RoleTool), llmtest.TextReply("sub done"), llmtest.TextReply("sub done"))
	h.srv.Enqueue(llmtest.ToolReply(agentCall("c1", "alpha", "task A", ""), agentCall("c2", "beta", "task B", "")), llmtest.TextReply("done"))

	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			case <-time.After(time.Millisecond):
			}
			h.writeConfig("fake/model-x", fmt.Sprintf("  sub: fake/model-%d\n", i%2+1))
		}
	})
	h.mustRun("delegate")
	close(stop)
	wg.Wait()

	byTask := map[string][]llmtest.Request{}
	for _, r := range h.srv.Requests() {
		if r.Model != "model-x" {
			byTask[r.Messages[1].Content] = append(byTask[r.Messages[1].Content], r)
		}
	}
	for _, task := range []string{"task A", "task B"} {
		reqs := byTask[task]
		if len(reqs) != 2 || reqs[0].Model != reqs[1].Model || reqs[0].Messages[0].Content != reqs[1].Messages[0].Content {
			t.Fatalf("%s did not use one snapshot: %+v", task, reqs)
		}
	}
}

// BenchmarkLoaderLoad measures one snapshot load with 6 agents and 11 skills.
func BenchmarkLoaderLoad(b *testing.B) {
	home, cwd := b.TempDir(), b.TempDir()
	configPath := filepath.Join(b.TempDir(), "config.yaml")
	files := map[string]string{}
	for i := range 6 {
		files[fmt.Sprintf(".agents/agents/agent%d.md", i)] = fmt.Sprintf("---\ndescription: agent %d\nmodel: fake/m\ntools: read, bash, agent\nskills: [skill0]\n---\nprompt %d", i, i)
	}
	for i := range 11 {
		files[fmt.Sprintf(".agents/skills/skill%d/SKILL.md", i)] = fmt.Sprintf("---\nname: skill%d\ndescription: skill %d\n---\nbody %d", i, i, i)
	}
	for rel, content := range files {
		path := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			b.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			b.Fatal(err)
		}
	}
	if err := os.WriteFile(configPath, []byte("default_model: fake/m\nproviders:\n  fake:\n    base_url: http://127.0.0.1\n"), 0o644); err != nil {
		b.Fatal(err)
	}
	l := &Loader{ConfigPath: configPath, Home: home, Cwd: cwd}
	for b.Loop() {
		snap, _, err := l.Load()
		if err != nil || len(snap.Catalog.Agents) != 7 || len(snap.Catalog.Skills) != 11 {
			b.Fatalf("%v %+v", err, snap)
		}
	}
}
