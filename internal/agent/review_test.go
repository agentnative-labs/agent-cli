package agent

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/snapshot"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

const reviewerModel = "model-r"

// newReviewHarness gives the parent a reviewer subagent with the changes, read and write tools
// over a project whose baseline is the state of files. An earlier run died without ending,
// so files the test then writes count as unreviewed agent work and are not absorbed.
func newReviewHarness(t *testing.T, review bool, files map[string]string) (*harness, *tool.Changes, string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	reviewer := Definition{Name: "reviewer", Description: "reviews", Prompt: "review", Model: "fake/" + reviewerModel,
		Tools: []string{tool.ChangesName, tool.ReadName, tool.WriteName}, Review: review}
	h := newSubHarness(t, []string{"reviewer"}, reviewer)
	changes := &tool.Changes{Store: &snapshot.Store{StateDir: filepath.Join(t.TempDir(), "state")}, Root: h.dir}
	h.params.Tools = tool.NewRegistry(h.probe, tool.Read{Cwd: h.dir}, tool.Write{Cwd: h.dir}, changes)
	writeFiles(t, h.dir, files)
	killed, err := changes.Store.BeginRun(context.Background(), h.dir)
	if err != nil {
		t.Fatal(err)
	}
	killed.Release()
	return h, changes, killed.Tree
}

func changesCall(id, path string) llmtest.Handler {
	args := `{}`
	if path != "" {
		args = `{"path":"` + path + `"}`
	}
	return llmtest.ToolReply(llmtest.Call(id, tool.ChangesName, args))
}

func baselineOf(t *testing.T, c *tool.Changes) string {
	t.Helper()
	tree, ok, err := c.Store.Baseline(context.Background(), c.Root)
	if !ok || err != nil {
		t.Fatalf("baseline %v %v", ok, err)
	}
	return tree
}

func warningsOf(h *harness) []string {
	var out []string
	for _, ev := range h.eventsCopy() {
		if ev.Kind == EventWarning {
			out = append(out, ev.Text)
		}
	}
	return out
}

func runParent(t *testing.T, h *harness) {
	t.Helper()
	h.srv.Enqueue(llmtest.ToolReply(agentCall("p1", "reviewer", "review it", "")), llmtest.TextReply("done"))
	if _, err := h.run(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestReviewerAdvancesToItsTree(t *testing.T) {
	h, c, base := newReviewHarness(t, true, map[string]string{"a.txt": "1\n"})
	writeFiles(t, h.dir, map[string]string{"a.txt": "2\n"})
	write := llmtest.Call("w1", tool.WriteName, `{"path":"late.txt","content":"late\n"}`)
	h.srv.Route(llmtest.ByModel(reviewerModel), changesCall("r1", ""), llmtest.ToolReply(write), llmtest.TextReply("fine"))
	runParent(t, h)

	moved := baselineOf(t, c)
	if moved == base {
		t.Fatal("the baseline did not move")
	}
	if w := warningsOf(h); len(w) != 0 {
		t.Fatalf("warnings %q", w)
	}
	// The file written after the reviewer's snapshot is still unreviewed.
	now, err := c.Store.Take(context.Background(), h.dir)
	if err != nil {
		t.Fatal(err)
	}
	left, err := c.Store.Diff(context.Background(), h.dir, moved, now)
	if err != nil || len(left) != 1 || left[0].Path != "late.txt" {
		t.Fatalf("left %+v %v", left, err)
	}
}

func TestReviewerOpeningNothingOrFailedKeepsBaseline(t *testing.T) {
	// Each big file's diff fits one path call, both together overflow the listing.
	big := strings.Repeat("a line of the big file\n", 1200)
	cases := []struct {
		name    string
		review  bool
		script  []llmtest.Handler
		warning string
		moves   bool
	}{
		{"too large, listing only", true, []llmtest.Handler{changesCall("r1", ""), llmtest.TextReply("fine")}, "did not open 3 of 3 changed files: big.txt, big2.txt, small.txt; they stay unreviewed", false},
		{"too large, every path asked", true, []llmtest.Handler{changesCall("r1", ""), changesCall("r2", "big.txt"), changesCall("r3", "big2.txt"), changesCall("r4", "small.txt"), llmtest.TextReply("fine")}, "", true},
		{"never called changes", true, []llmtest.Handler{llmtest.TextReply("fine")}, "never called changes", false},
		{"failed run", true, []llmtest.Handler{changesCall("r1", "big.txt"), changesCall("r2", "small.txt"), llmtest.Status(http.StatusBadRequest, nil, `{"error":"bad"}`)}, "", false},
		{"not a reviewer", false, []llmtest.Handler{changesCall("r1", "big.txt"), changesCall("r2", "small.txt"), llmtest.TextReply("fine")}, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, c, base := newReviewHarness(t, tc.review, map[string]string{"small.txt": "s\n"})
			writeFiles(t, h.dir, map[string]string{"big.txt": big, "big2.txt": big, "small.txt": "t\n"})
			h.srv.Route(llmtest.ByModel(reviewerModel), tc.script...)
			runParent(t, h)
			if moved := baselineOf(t, c) != base; moved != tc.moves {
				t.Fatalf("baseline moved %v, want %v", moved, tc.moves)
			}
			w := warningsOf(h)
			if tc.warning == "" && len(w) != 0 || tc.warning != "" && (len(w) != 1 || !strings.Contains(w[0], tc.warning)) {
				t.Fatalf("warnings %q, want %q", w, tc.warning)
			}
		})
	}
}

func TestReviewFieldIsUserLevelOnly(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	writeFiles(t, home, map[string]string{
		".agents/agents/userrev.md": "---\ndescription: d\ntools: [changes]\nreview: true\n---\nx",
		".agents/agents/plain.md":   "---\ndescription: d\nreview: false\n---\nx",
		".agents/agents/badrev.md":  "---\ndescription: d\nreview: maybe\n---\nx",
	})
	writeFiles(t, cwd, map[string]string{".agents/agents/projrev.md": "---\ndescription: d\nreview: true\n---\nx"})
	cat := Load(testConfig(t, "http://127.0.0.1"), home, cwd)
	if d := cat.Agents["userrev"]; !d.Review || !slices.Contains(d.Tools, tool.ChangesName) {
		t.Fatalf("user-level reviewer %+v", d)
	}
	if cat.Agents["plain"].Review || cat.Agents["projrev"].Review || builtinDefault.Review {
		t.Fatal("review set where it must not be")
	}
	if _, ok := cat.Agents["badrev"]; ok {
		t.Fatal("a non-boolean review value loaded")
	}
	warnings := strings.Join(cat.Warnings, "\n")
	if !strings.Contains(warnings, filepath.Join(cwd, ".agents/agents/projrev.md")+": review: true is honoured only in user-level agent files") {
		t.Fatalf("warnings:\n%s", warnings)
	}
	if slices.Contains(builtinDefault.Tools, tool.ChangesName) {
		t.Fatal("changes is not opt-in")
	}
}

func TestTopLevelRunSetsBaselineOrWarnsOnce(t *testing.T) {
	h := newHarness(t, 5, llmtest.TextReply("one"))
	t.Setenv("HOME", t.TempDir())
	writeFiles(t, h.dir, map[string]string{"a.txt": "a\n"})
	c := &tool.Changes{Store: &snapshot.Store{StateDir: t.TempDir()}, Root: h.dir}
	h.params.Definition.Tools = []string{probeName}
	h.params.Tools = tool.NewRegistry(h.probe, c)
	if _, err := h.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if baselineOf(t, c) == "" || len(warningsOf(h)) != 0 {
		t.Fatalf("warnings %q", warningsOf(h))
	}

	off := &tool.Changes{Store: &snapshot.Store{StateDir: t.TempDir(), Git: filepath.Join(t.TempDir(), "no-git")}, Root: h.dir}
	h.params.Tools = tool.NewRegistry(h.probe, off)
	for range 2 {
		h.params.Conversation = &Conversation{}
		h.srv.Enqueue(llmtest.TextReply("again"))
		if _, err := h.run(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	w := warningsOf(h)
	if len(w) != 1 || !strings.Contains(w[0], "review tracking is off") || !errors.Is(off.Store.Disabled(), snapshot.ErrGitMissing) {
		t.Fatalf("warnings %q, disabled %v", w, off.Store.Disabled())
	}
}
