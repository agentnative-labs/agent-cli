package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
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
// over a project of files; the parent can write.
func newReviewHarness(t *testing.T, review bool, files map[string]string) (*harness, *tool.Changes) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	reviewer := Definition{Name: "reviewer", Description: "reviews", Prompt: "review", Model: "fake/" + reviewerModel,
		Tools: []string{tool.ChangesName, tool.ReadName, tool.WriteName}, Review: review}
	h := newSubHarness(t, []string{"reviewer"}, reviewer)
	changes := &tool.Changes{Store: &snapshot.Store{StateDir: filepath.Join(t.TempDir(), "state")}, Root: h.dir}
	h.params.Tools = tool.NewRegistry(h.probe, tool.Read{Cwd: h.dir}, tool.Write{Cwd: h.dir}, changes)
	h.params.Definition.Tools = []string{probeName, tool.WriteName}
	writeFiles(t, h.dir, files)
	return h, changes
}

func changesCall(id, path string) llmtest.Handler {
	args := `{}`
	if path != "" {
		args = `{"path":"` + path + `"}`
	}
	return llmtest.ToolReply(llmtest.Call(id, tool.ChangesName, args))
}

// trackedRun is a top-level run after its start, for tests that call its methods directly.
func trackedRun(t *testing.T, h *harness) *run {
	t.Helper()
	r := &run{RunParams: h.params, id: "PARENT"}
	r.trackReviews(context.Background())
	if r.scope == nil {
		t.Fatalf("no review scope: %q", warningsOf(h))
	}
	return r
}

// unreviewedOf lists what a review started now would show.
func unreviewedOf(t *testing.T, r *run, c *tool.Changes) []string {
	t.Helper()
	ctx := context.Background()
	tree, err := c.Store.Take(ctx, c.Root)
	if err != nil {
		t.Fatal(err)
	}
	changes, err := c.Store.Diff(ctx, c.Root, r.scope.Base(), tree)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, ch := range changes {
		out = append(out, string(ch.Status)+" "+ch.Path)
	}
	return out
}

// listedFiles are the status lines of the reviewer's last changes result.
func listedFiles(t *testing.T, h *harness) []string {
	t.Helper()
	reqs := requestsFor(h, reviewerModel)
	msgs := toolMessages(t, reqs[len(reqs)-1])
	list, _, _ := strings.Cut(msgs[len(msgs)-1].Content, "\n\n")
	return strings.Split(strings.TrimSpace(list), "\n")[1:]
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

// runParent makes the parent answer with script and then end its turn.
func runParent(t *testing.T, h *harness, script ...llmtest.Handler) {
	t.Helper()
	h.srv.Enqueue(append(script, llmtest.TextReply("done"))...)
	runGate(t, h, "done")
}

func TestReviewerAdvancesToItsTree(t *testing.T) {
	h, _ := newReviewHarness(t, true, map[string]string{"a.txt": "1\n"})
	h.srv.Route(llmtest.ByModel(reviewerModel), changesCall("r1", ""), writeReply("w2", "late.txt"), llmtest.TextReply("fine"),
		changesCall("s1", ""), llmtest.TextReply("fine"))
	runParent(t, h, writeReply("w1", "a.txt"), reviewerCall("p1"), reviewerCall("p2"))
	// The file written after the first reviewer's snapshot is all that is left.
	if got := listedFiles(t, h); !slices.Equal(got, []string{"added late.txt"}) {
		t.Fatalf("listed %q", got)
	}
	if w := warningsOf(h); len(w) != 0 {
		t.Fatalf("warnings %q", w)
	}
}

func TestReviewerOpeningNothingOrFailedKeepsBase(t *testing.T) {
	// Each big file's diff fits one path call, both together overflow the listing.
	big := strings.Repeat("a line of the big file\n", 1200)
	cases := []struct {
		name    string
		review  bool
		script  []llmtest.Handler
		warning string
		moves   bool
	}{
		{"too large, listing only", true, []llmtest.Handler{changesCall("r1", ""), llmtest.TextReply("fine")}, "did not open 3 of 3 changed files: big.txt, big2.txt, small.txt", false},
		{"too large, every path asked", true, []llmtest.Handler{changesCall("r1", ""), changesCall("r2", "big.txt"), changesCall("r3", "big2.txt"), changesCall("r4", "small.txt"), llmtest.TextReply("fine")}, "", true},
		{"never called changes", true, []llmtest.Handler{llmtest.TextReply("fine")}, "never called changes", false},
		{"failed run", true, []llmtest.Handler{changesCall("r1", "big.txt"), changesCall("r2", "small.txt"), llmtest.Status(http.StatusBadRequest, nil, `{"error":"bad"}`)}, "", false},
		{"not a reviewer", false, []llmtest.Handler{changesCall("r1", "big.txt"), changesCall("r2", "small.txt"), llmtest.TextReply("fine")}, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := newReviewHarness(t, tc.review, map[string]string{"small.txt": "s\n"})
			r := trackedRun(t, h)
			base := r.scope.Base()
			writeFiles(t, h.dir, map[string]string{"big.txt": big, "big2.txt": big, "small.txt": "t\n"})
			h.srv.Route(llmtest.ByModel(reviewerModel), tc.script...)
			r.runSubagent(context.Background(), "p1", json.RawMessage(`{"agent":"reviewer","prompt":"review it"}`))
			if moved := r.scope.Base() != base; moved != tc.moves {
				t.Fatalf("base moved %v, want %v", moved, tc.moves)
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

func TestTopLevelRunTracksOrWarnsOnce(t *testing.T) {
	h := newHarness(t, 5, llmtest.TextReply("one"))
	t.Setenv("HOME", t.TempDir())
	writeFiles(t, h.dir, map[string]string{"a.txt": "a\n"})
	c := &tool.Changes{Store: &snapshot.Store{StateDir: t.TempDir()}, Root: h.dir}
	h.params.Definition.Tools = []string{probeName}
	h.params.Tools = tool.NewRegistry(h.probe, c)
	if _, err := h.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(c.Store.Dir(c.Root)); err != nil || len(warningsOf(h)) != 0 {
		t.Fatalf("store %v, warnings %q", err, warningsOf(h))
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
