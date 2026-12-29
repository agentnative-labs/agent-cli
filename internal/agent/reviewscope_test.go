package agent

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

// Files of the snapshot store's private directory.
const (
	storePinDir   = "refs/agentcli/pins"
	storeLockFile = "lock"
)

// pinsOf maps the pinned names of the project to their trees. It does not stop the test, so
// tools may call it from their goroutine.
func pinsOf(t *testing.T, c *tool.Changes) map[string]string {
	t.Helper()
	dir := filepath.Join(c.Store.Dir(c.Root), storePinDir)
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		t.Error(err)
	}
	pins := map[string]string{}
	for _, e := range entries {
		tree, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Error(err)
		}
		pins[e.Name()] = strings.TrimSpace(string(tree))
	}
	return pins
}

// Neither edits made before a run nor what an earlier run left unopened reach its reviewer,
// and the warning counts this run's files only.
func TestReviewCoversOnlyThisRun(t *testing.T) {
	big := strings.Repeat("a line longer than the output cap in total\n", 3000)
	h, _ := newReviewHarness(t, true, map[string]string{"a.txt": "1\n"})
	writeFiles(t, h.dir, map[string]string{"a.txt": "formatted\n", "pulled.txt": "x\n"})
	h.srv.Route(llmtest.ByModel(reviewerModel), changesCall("r1", ""), llmtest.TextReply("fine"),
		changesCall("s1", ""), llmtest.TextReply("fine"))
	runParent(t, h, llmtest.ToolReply(writeCall("w1", "first.txt", big)), reviewerCall("p1"))
	if got := listedFiles(t, h); !slices.Equal(got, []string{"added first.txt"}) {
		t.Fatalf("first run listed %q", got)
	}
	want := []string{"reviewer reviewer did not open 1 of 1 changed files: first.txt"}
	if w := warningsOf(h); !slices.Equal(w, want) {
		t.Fatalf("warnings %q, want %q", w, want)
	}

	runParent(t, h, writeReply("w2", "second.txt"), reviewerCall("p2"))
	if got := listedFiles(t, h); !slices.Equal(got, []string{"added second.txt"}) {
		t.Fatalf("second run listed %q", got)
	}
	if w := warningsOf(h); len(w) != 1 {
		t.Fatalf("warnings %q", w)
	}
}

// A reviewer that a subagent called reviews for the top-level run.
func TestNestedReviewerMovesTheRunsBase(t *testing.T) {
	h, c := newReviewHarness(t, true, nil)
	h.params.Catalog.Agents["helper"] = Definition{Name: "helper", Description: "helps", Prompt: "help", Model: "fake/model-h",
		Tools: []string{tool.WriteName}, Callable: []string{"reviewer"}}
	h.params.Definition.Callable = append(h.params.Definition.Callable, "helper")
	h.srv.Route(llmtest.ByModel(reviewerModel), changesCall("r1", ""), llmtest.TextReply("fine"),
		changesCall("s1", ""), llmtest.TextReply("fine"))
	h.srv.Route(llmtest.ByModel("model-h"), writeReply("w2", "b.txt"), reviewerCall("q1"), llmtest.TextReply("helped"))
	runParent(t, h, writeReply("w1", "a.txt"), llmtest.ToolReply(agentCall("p1", "helper", "write b", "")),
		writeReply("w3", "c.txt"), reviewerCall("p2"))
	if got := listedFiles(t, h); !slices.Equal(got, []string{"added c.txt"}) {
		t.Fatalf("listed %q", got)
	}
	if pins := pinsOf(t, c); len(pins) != 0 {
		t.Fatalf("pins left: %v", pins)
	}
}

// The earlier run's unreviewed write matters: a baseline kept between runs would list it and
// the edit made after it.
func TestTopLevelReviewerSeesNoEarlierChanges(t *testing.T) {
	h, _ := newReviewHarness(t, true, map[string]string{"a.txt": "1\n"})
	runParent(t, h, writeReply("w1", "earlier.txt"))
	writeFiles(t, h.dir, map[string]string{"a.txt": "2\n"})
	h.params.Conversation = &Conversation{}
	h.params.Definition = h.params.Catalog.Agents["reviewer"]
	h.srv.Enqueue(changesCall("r1", ""), llmtest.TextReply("nothing"))
	runGate(t, h, "nothing")
	msgs := toolMessages(t, requestsFor(h, reviewerModel)[1])
	if len(msgs) != 1 || !strings.HasPrefix(msgs[0].Content, "No changes since this run started") ||
		strings.Contains(msgs[0].Content, "a.txt") || strings.Contains(msgs[0].Content, "earlier.txt") {
		t.Fatalf("changes result %+v", msgs)
	}
}

func TestBasePinFollowsTheBase(t *testing.T) {
	h, c := newReviewHarness(t, true, map[string]string{"a.txt": "1\n"})
	r := trackedRun(t, h)
	start := r.scope.Base()
	if pins := pinsOf(t, c); len(pins) != 1 || pins[r.basePin] != start {
		t.Fatalf("pins %v, want %s at %s", pins, r.basePin, start)
	}
	writeFiles(t, h.dir, map[string]string{"a.txt": "2\n"})
	openChanged(t, r, c, "R", "")
	r.finishReview(context.Background(), h.params.Catalog.Agents["reviewer"], "R", nil)
	if pins := pinsOf(t, c); r.scope.Base() == start || len(pins) != 1 || pins[r.basePin] != r.scope.Base() {
		t.Fatalf("pins %v, want %s at %s", pins, r.basePin, r.scope.Base())
	}
	r.endReviews(context.Background())
	if pins := pinsOf(t, c); len(pins) != 0 {
		t.Fatalf("pins left: %v", pins)
	}
}

func TestBasePinIsGoneAfterTheRun(t *testing.T) {
	cases := []struct {
		name    string
		onStart func(c *tool.Changes, cancel context.CancelFunc)
		after   llmtest.Handler
		ok      bool
	}{
		{"finished", func(*tool.Changes, context.CancelFunc) {}, llmtest.TextReply("done"), true},
		{"failed", func(*tool.Changes, context.CancelFunc) {}, llmtest.Status(http.StatusBadRequest, nil, `{"error":"bad"}`), false},
		{"cancelled", func(_ *tool.Changes, cancel context.CancelFunc) { cancel() }, nil, false},
		{"tracking off meanwhile", func(c *tool.Changes, _ context.CancelFunc) { c.Store.Disable(errors.New("broken")) }, llmtest.TextReply("done"), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, c := newReviewHarness(t, true, map[string]string{"a.txt": "1\n"})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			h.probe.onStart = func(string) {
				if pins := pinsOf(t, c); len(pins) != 1 {
					t.Errorf("pins during the run: %v", pins)
				}
				tc.onStart(c, cancel)
			}
			h.srv.Enqueue(llmtest.ToolReply(probeCall("c1", "look", 0)))
			if tc.after != nil {
				h.srv.Enqueue(tc.after)
			}
			if _, err := h.run(ctx); (err == nil) != tc.ok {
				t.Fatalf("err %v", err)
			}
			if pins := pinsOf(t, c); len(h.probe.started) != 1 || len(pins) != 0 {
				t.Fatalf("%d probes, pins left: %v", len(h.probe.started), pins)
			}
		})
	}
}

func TestRunCancelledAtStartKeepsTracking(t *testing.T) {
	h, c := newReviewHarness(t, true, map[string]string{"a.txt": "1\n"})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := h.run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v", err)
	}
	if c.Store.Disabled() != nil || len(warningsOf(h)) != 0 {
		t.Fatalf("disabled %v, warnings %q", c.Store.Disabled(), warningsOf(h))
	}
}

// Another process holds the store lock past the short end timeout of a cancelled run, which
// has three trees to unpin within it.
func TestCancelledRunGivesUpOnBusyStore(t *testing.T) {
	h, c := newReviewHarness(t, true, map[string]string{"a.txt": "1\n"})
	h.params.Definition.Tools = append(h.params.Definition.Tools, tool.ChangesName)
	var cancelledAt time.Time
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.probe.onStart = func(string) {
		storeLock, err := os.OpenFile(filepath.Join(c.Store.Dir(c.Root), storeLockFile), os.O_RDWR, 0)
		if err != nil {
			t.Error(err)
			return
		}
		t.Cleanup(func() { _ = storeLock.Close() })
		if err := syscall.Flock(int(storeLock.Fd()), syscall.LOCK_EX); err != nil {
			t.Error(err)
		}
		cancelledAt = time.Now()
		cancel()
	}
	h.srv.Enqueue(changesCall("r1", ""), llmtest.ToolReply(probeCall("c1", "stop", 0)))
	if _, err := h.run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v", err)
	}
	if took := time.Since(cancelledAt); took >= 2*cancelledEndTimeout {
		t.Fatalf("closing the cancelled run took %s", took)
	}
	if c.Store.Disabled() != nil || len(warningsOf(h)) != 0 {
		t.Fatalf("disabled %v, warnings %q", c.Store.Disabled(), warningsOf(h))
	}
}
