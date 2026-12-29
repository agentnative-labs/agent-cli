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
// first changes call; the one it skips is all the run's next review lists besides later edits.
func TestReviewerAdvancesOpenedFilesOnly(t *testing.T) {
	h, _ := newReviewHarness(t, true, map[string]string{"gone.txt": "x\n", "late.txt": "1\n", "skip.txt": "1\n"})
	h.probe.onStart = func(string) {
		if err := os.Remove(filepath.Join(h.dir, "gone.txt")); err != nil {
			t.Error(err)
		}
	}
	h.srv.Route(llmtest.ByModel(reviewerModel),
		readReply("r1", "early.txt"), changesCall("r2", ""), changesCall("r3", "diff.txt"), changesCall("r4", "cut.txt"),
		readReply("r5", filepath.Join(h.dir, "late.txt")), readReply("r6", "missing.txt"), llmtest.TextReply("fine"),
		changesCall("s1", ""), llmtest.TextReply("fine"))
	runParent(t, h,
		llmtest.ToolReply(probeCall("c1", "remove", 0),
			writeCall("w1", "cut.txt", strings.Repeat("a line longer than the output cap in total\n", 3000)),
			writeCall("w2", "diff.txt", "d\n"), writeCall("w3", "early.txt", "e\n"),
			writeCall("w4", "late.txt", "2\n"), writeCall("w5", "skip.txt", "2\n")),
		reviewerCall("p1"), writeReply("w6", "diff.txt"), reviewerCall("p2"))
	if got := listedFiles(t, h); !slices.Equal(got, []string{"modified diff.txt", "modified skip.txt"}) {
		t.Fatalf("listed %q", got)
	}
	want := []string{"reviewer reviewer did not open 1 of 6 changed files: skip.txt"}
	if w := warningsOf(h); !slices.Equal(w, want) {
		t.Fatalf("warnings %q, want %q", w, want)
	}
}

// openChanged lets a reviewer run of r's scope call changes for each path; "" lists.
func openChanged(t *testing.T, r *run, c *tool.Changes, runID string, paths ...string) {
	t.Helper()
	c.Bind(runID, r.scope)
	for _, path := range paths {
		args, _ := json.Marshal(map[string]string{tool.ArgPath: path})
		if res := c.Run(context.Background(), tool.Call{RunID: runID, Args: args}); res.IsError {
			t.Fatal(res.Text)
		}
	}
}

// Parallel reviewers that split the files diff from the same base; both reviews count.
func TestParallelReviewersBothAdvance(t *testing.T) {
	for _, order := range [][]string{{"FIRST", "SECOND"}, {"SECOND", "FIRST"}} {
		t.Run(order[0], func(t *testing.T) {
			h, c := newReviewHarness(t, true, map[string]string{"a.txt": "1\n", "b.txt": "1\n", "c.txt": "1\n"})
			r := trackedRun(t, h)
			writeFiles(t, h.dir, map[string]string{"a.txt": "2\n", "b.txt": "2\n", "c.txt": "2\n"})
			openChanged(t, r, c, "FIRST", "a.txt")
			openChanged(t, r, c, "SECOND", "b.txt", "c.txt")
			left := map[string][]string{"FIRST": {"modified b.txt", "modified c.txt"}, "SECOND": {"modified a.txt"}}
			def := h.params.Catalog.Agents["reviewer"]

			r.finishReview(context.Background(), def, order[0], nil)
			if got := unreviewedOf(t, r, c); !slices.Equal(got, left[order[0]]) {
				t.Fatalf("after %s: %q", order[0], got)
			}
			r.finishReview(context.Background(), def, order[1], nil)
			if got := unreviewedOf(t, r, c); len(got) != 0 {
				t.Fatalf("still listed: %q", got)
			}
		})
	}
}

func TestReviewersOpeningTheSameFilesBothAdvance(t *testing.T) {
	h, c := newReviewHarness(t, true, map[string]string{"a.txt": "1\n", "b.txt": "1\n"})
	r := trackedRun(t, h)
	writeFiles(t, h.dir, map[string]string{"a.txt": "2\n", "b.txt": "2\n"})
	openChanged(t, r, c, "FIRST", "a.txt")
	openChanged(t, r, c, "SECOND", "a.txt")
	for _, id := range []string{"FIRST", "SECOND"} {
		r.finishReview(context.Background(), h.params.Catalog.Agents["reviewer"], id, nil)
		if got := unreviewedOf(t, r, c); !slices.Equal(got, []string{"modified b.txt"}) {
			t.Fatalf("after %s: %q", id, got)
		}
	}
	warning := "reviewer reviewer did not open 1 of 2 changed files: b.txt"
	if w := warningsOf(h); !slices.Equal(w, []string{warning, warning}) {
		t.Fatalf("warnings %q", w)
	}
}

func TestUnopenedWarningNamesThreeFiles(t *testing.T) {
	files := map[string]string{"a.txt": "1\n", "b.txt": "1\n", "c.txt": "1\n", "d.txt": "1\n", "e.txt": "1\n"}
	h, c := newReviewHarness(t, true, files)
	r := trackedRun(t, h)
	for name := range files {
		writeFiles(t, h.dir, map[string]string{name: "2\n"})
	}
	openChanged(t, r, c, "R", "a.txt")
	r.finishReview(context.Background(), h.params.Catalog.Agents["reviewer"], "R", nil)
	want := []string{"reviewer reviewer did not open 4 of 5 changed files: b.txt, c.txt, d.txt and 1 more"}
	if w := warningsOf(h); !slices.Equal(w, want) {
		t.Fatalf("warnings %q, want %q", w, want)
	}
}

func TestReviewerWarnsWhenTheAdvanceFails(t *testing.T) {
	h, c := newReviewHarness(t, true, map[string]string{"a.txt": "1\n"})
	r := trackedRun(t, h)
	base := r.scope.Base()
	writeFiles(t, h.dir, map[string]string{"a.txt": "2\n"})
	openChanged(t, r, c, "R", "")
	c.Store.StateDir = ""
	r.finishReview(context.Background(), h.params.Catalog.Agents["reviewer"], "R", nil)
	want := []string{"reviewer reviewer finished, but the review base of this run could not be moved: " + snapshot.ErrNoStateDir.Error()}
	if w := warningsOf(h); !slices.Equal(w, want) || r.scope.Base() != base {
		t.Fatalf("warnings %q, want %q; base %s, want %s", w, want, r.scope.Base(), base)
	}
}

// Both providers' call paths record a reviewer's successful reads and nobody else's.
func TestOnlyReviewerReadsAreRecorded(t *testing.T) {
	big := strings.Repeat("a line longer than the output cap in total\n", 3000)
	for _, review := range []bool{true, false} {
		h, c := newReviewHarness(t, review, map[string]string{})
		scope := trackedRun(t, h).scope
		writeFiles(t, h.dir, map[string]string{"bridged.txt": big, "looped.txt": big})
		p := h.params
		p.Definition = p.Catalog.Agents["reviewer"]
		r := &run{RunParams: p, id: "R", allowed: map[string]bool{tool.ReadName: true, tool.ChangesName: true}}
		c.Bind(r.id, scope)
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
