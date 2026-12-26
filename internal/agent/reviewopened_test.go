package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/snapshot"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

func readReply(id, path string) llmtest.Handler {
	return llmtest.ToolReply(llmtest.Call(id, tool.ReadName, `{"path":"`+path+`","limit":1}`))
}

// The reviewer opens files by diff, by a cut diff and by reading them before and after its
// first changes call; the one it skips is all the next review lists besides later edits.
func TestReviewerAdvancesOpenedFilesOnly(t *testing.T) {
	h, c, _ := newReviewHarness(t, true, map[string]string{"gone.txt": "x\n", "late.txt": "1\n", "skip.txt": "1\n"})
	writeFiles(t, h.dir, map[string]string{
		"cut.txt":  strings.Repeat("a line longer than the output cap in total\n", 3000),
		"diff.txt": "d\n", "early.txt": "e\n", "late.txt": "2\n", "skip.txt": "2\n",
	})
	if err := os.Remove(filepath.Join(h.dir, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	h.srv.Route(llmtest.ByModel(reviewerModel),
		readReply("r1", "early.txt"), changesCall("r2", ""), changesCall("r3", "diff.txt"), changesCall("r4", "cut.txt"),
		readReply("r5", filepath.Join(h.dir, "late.txt")), readReply("r6", "missing.txt"), llmtest.TextReply("fine"),
		changesCall("s1", ""), llmtest.TextReply("fine"))
	runParent(t, h)
	want := []string{"reviewer reviewer did not open 1 of 6 changed files: skip.txt; they stay unreviewed"}
	if w := warningsOf(h); !slices.Equal(w, want) {
		t.Fatalf("warnings %q, want %q", w, want)
	}

	writeFiles(t, h.dir, map[string]string{"diff.txt": "later\n"})
	runParent(t, h)
	if got := listedFiles(t, h); !slices.Equal(got, []string{"modified diff.txt", "modified skip.txt"}) {
		t.Fatalf("listed %q", got)
	}
	if w := warningsOf(h); len(w) != 1 {
		t.Fatalf("the full diff left warnings %q", w)
	}
	if baselineOf(t, c) != treeOf(t, c) {
		t.Fatal("the second review left something unreviewed")
	}
}

func openChanged(t *testing.T, c *tool.Changes, runID string, paths ...string) {
	t.Helper()
	for _, path := range paths {
		args, _ := json.Marshal(map[string]string{tool.ArgPath: path})
		if res := c.Run(context.Background(), tool.Call{RunID: runID, Args: args}); res.IsError {
			t.Fatal(res.Text)
		}
	}
}

// Two reviewers diff from the same baseline; the one that finishes second loses its advance.
func TestReviewerLosingTheBaselineWarns(t *testing.T) {
	h, c, base := newReviewHarness(t, true, map[string]string{"a.txt": "1\n", "b.txt": "1\n", "c.txt": "1\n"})
	writeFiles(t, h.dir, map[string]string{"a.txt": "2\n", "b.txt": "2\n", "c.txt": "2\n"})
	ctx := context.Background()
	openChanged(t, c, "FIRST", "a.txt")
	openChanged(t, c, "SECOND", "b.txt", "c.txt")
	r := &run{RunParams: h.params, id: "PARENT"}
	def := h.params.Catalog.Agents["reviewer"]

	r.finishReview(ctx, def, "FIRST", nil)
	first := baselineOf(t, c)
	if first == base {
		t.Fatal("the first reviewer did not move the baseline")
	}
	r.finishReview(ctx, def, "SECOND", nil)
	if got := baselineOf(t, c); got != first {
		t.Fatalf("the second reviewer moved the baseline to %s, want %s", got, first)
	}
	want := []string{
		"reviewer reviewer did not open 2 of 3 changed files: b.txt, c.txt; they stay unreviewed",
		movedWarning,
	}
	if w := warningsOf(h); !slices.Equal(w, want) {
		t.Fatalf("warnings %q, want %q", w, want)
	}
}

func TestUnopenedWarningNamesThreeFiles(t *testing.T) {
	files := map[string]string{"a.txt": "1\n", "b.txt": "1\n", "c.txt": "1\n", "d.txt": "1\n", "e.txt": "1\n"}
	h, c, _ := newReviewHarness(t, true, files)
	for name := range files {
		writeFiles(t, h.dir, map[string]string{name: "2\n"})
	}
	openChanged(t, c, "R", "a.txt")
	r := &run{RunParams: h.params, id: "PARENT"}
	r.finishReview(context.Background(), h.params.Catalog.Agents["reviewer"], "R", nil)
	want := []string{"reviewer reviewer did not open 4 of 5 changed files: b.txt, c.txt, d.txt and 1 more; they stay unreviewed"}
	if w := warningsOf(h); !slices.Equal(w, want) {
		t.Fatalf("warnings %q, want %q", w, want)
	}
}

const movedWarning = "reviewer reviewer: the review baseline changed during the review (another reviewer or /reviewed), " +
	"so this review did not move it; the next review lists what is still unreviewed"

func TestReviewAfterTheBaselineMoved(t *testing.T) {
	big := strings.Repeat("a line longer than the output cap in total\n", 3000)
	for _, tc := range []struct {
		name  string
		edits map[string]string
		want  []string
	}{
		{"no changes", nil, nil},
		{"nothing opened", map[string]string{"a.txt": big}, []string{movedWarning}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, c, base := newReviewHarness(t, true, map[string]string{"a.txt": "1\n"})
			writeFiles(t, h.dir, tc.edits)
			openChanged(t, c, "R", "")
			if rev, ok := c.Reviewed("R"); !ok || rev.Changed != len(tc.edits) || len(rev.Unopened) != len(tc.edits) {
				t.Fatalf("review %+v %v", rev, ok)
			}
			writeFiles(t, h.dir, map[string]string{"other.txt": "x\n"})
			other := treeOf(t, c)
			if err := c.Store.SetBaseline(context.Background(), c.Root, other); err != nil {
				t.Fatal(err)
			}
			r := &run{RunParams: h.params, id: "PARENT"}
			r.finishReview(context.Background(), h.params.Catalog.Agents["reviewer"], "R", nil)
			if got := baselineOf(t, c); got != other || got == base {
				t.Fatalf("baseline %s, want %s", got, other)
			}
			if w := warningsOf(h); !slices.Equal(w, tc.want) {
				t.Fatalf("warnings %q, want %q", w, tc.want)
			}
		})
	}
}

func TestReviewerWarnsWhenTheAdvanceFails(t *testing.T) {
	h, c, _ := newReviewHarness(t, true, map[string]string{"a.txt": "1\n"})
	writeFiles(t, h.dir, map[string]string{"a.txt": "2\n"})
	openChanged(t, c, "R", "")
	c.Store.StateDir = ""
	r := &run{RunParams: h.params, id: "PARENT"}
	r.finishReview(context.Background(), h.params.Catalog.Agents["reviewer"], "R", nil)
	want := []string{"reviewer reviewer finished, but the review baseline could not be moved: " + snapshot.ErrNoStateDir.Error()}
	if w := warningsOf(h); !slices.Equal(w, want) {
		t.Fatalf("warnings %q, want %q", w, want)
	}
}

// The second reviewer loses the compare and set, but the baseline already is its own result.
func TestReviewersOpeningTheSameFilesBothAdvance(t *testing.T) {
	h, c, base := newReviewHarness(t, true, map[string]string{"a.txt": "1\n", "b.txt": "1\n"})
	writeFiles(t, h.dir, map[string]string{"a.txt": "2\n", "b.txt": "2\n"})
	openChanged(t, c, "FIRST", "a.txt")
	openChanged(t, c, "SECOND", "a.txt")
	r := &run{RunParams: h.params, id: "PARENT"}
	def := h.params.Catalog.Agents["reviewer"]

	r.finishReview(context.Background(), def, "FIRST", nil)
	first := baselineOf(t, c)
	r.finishReview(context.Background(), def, "SECOND", nil)
	if got := baselineOf(t, c); first == base || got != first {
		t.Fatalf("baseline %s after %s, from %s", got, first, base)
	}
	warning := "reviewer reviewer did not open 1 of 2 changed files: b.txt; they stay unreviewed"
	if w := warningsOf(h); !slices.Equal(w, []string{warning, warning}) {
		t.Fatalf("warnings %q", w)
	}
}

// Both providers' call paths record a reviewer's successful reads and nobody else's.
func TestOnlyReviewerReadsAreRecorded(t *testing.T) {
	big := strings.Repeat("a line longer than the output cap in total\n", 3000)
	for _, review := range []bool{true, false} {
		h, c, _ := newReviewHarness(t, review, map[string]string{})
		writeFiles(t, h.dir, map[string]string{"bridged.txt": big, "looped.txt": big})
		p := h.params
		p.Definition = p.Catalog.Agents["reviewer"]
		r := &run{RunParams: p, id: "R", allowed: map[string]bool{tool.ReadName: true, tool.ChangesName: true}}
		ctx := context.Background()
		if res := r.runTool(ctx, llmtest.Call("c1", tool.ReadName, `{"path":"looped.txt"}`)); res.IsError {
			t.Fatal(res.Text)
		}
		call := r.bridgedCall(make(chan struct{}, maxBridgedSubagents))
		for _, name := range []string{tool.ReadName, tool.ChangesName} {
			args := json.RawMessage(`{}`)
			if name == tool.ReadName {
				args = json.RawMessage(`{"path":"bridged.txt"}`)
			}
			if res := call(ctx, name, args); res.IsError {
				t.Fatal(res.Text)
			}
		}
		rev, ok := c.Reviewed("R")
		unopened := 2
		if review {
			unopened = 0
		}
		if !ok || rev.Changed != 2 || len(rev.Unopened) != unopened {
			t.Fatalf("review %v: %+v %v", review, rev, ok)
		}
	}
}
