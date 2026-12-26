package agent

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/llmtest"
)

func TestGateIgnoresImageOnlyTurn(t *testing.T) {
	h := newGateHarness(t, true)
	h.srv.Enqueue(writeReply("w1", "art.png"), llmtest.TextReply("done"))
	runGate(t, h, "done")
	if len(nudges(h)) != 0 || len(warningsOf(h)) != 0 {
		t.Fatalf("gate fired: %+v %q", nudges(h), warningsOf(h))
	}
}

func TestGateListsOnlyCode(t *testing.T) {
	h, changes, _ := newReviewHarness(t, true, map[string]string{"a.txt": "1\n"})
	h.params.Interactive = true
	h.params.Definition.Tools = []string{probeName, "write"}

	// A baseline from before images were excluded.
	writeFiles(t, h.dir, map[string]string{"old.png": "old"})
	store := changes.Store.Dir(h.dir)
	index := filepath.Join(t.TempDir(), "index")
	withIndex := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"--git-dir=" + store, "--work-tree=" + h.dir}, args...)...)
		cmd.Dir = h.dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_INDEX_FILE="+index)
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return strings.TrimSpace(string(out))
	}
	withIndex("read-tree", baselineOf(t, changes))
	withIndex("update-index", "--add", "--", "old.png")
	if err := changes.Store.SetBaseline(context.Background(), h.dir, withIndex("write-tree")); err != nil {
		t.Fatal(err)
	}

	h.srv.Route(llmtest.ByModel(reviewerModel), changesCall("r1", ""), llmtest.TextReply("fine"))
	h.srv.Enqueue(writeReply("w1", "art.png"), writeReply("w2", "b.go"), llmtest.TextReply("done"),
		reviewerCall("p1"), llmtest.TextReply("reviewed"))
	runGate(t, h, "reviewed")

	n := nudges(h)
	if len(n) != 1 || !strings.Contains(n[0].Text, gateMark+" 1 files: b.go.") {
		t.Fatalf("nudges %+v", n)
	}
	reqs := requestsFor(h, reviewerModel)
	listing := reqs[len(reqs)-1].Messages[len(reqs[len(reqs)-1].Messages)-1].Content
	if !strings.Contains(listing, "b.go") || strings.Contains(listing, ".png") {
		t.Fatalf("changes listing:\n%s", listing)
	}
}
