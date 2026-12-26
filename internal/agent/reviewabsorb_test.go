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
	pendingMarker = "pending"
	storeLockFile = "lock"
)

// newAbsorbHarness is the review harness with a clean marker and a parent that can write.
func newAbsorbHarness(t *testing.T) (*harness, *tool.Changes) {
	t.Helper()
	h, c, _ := newReviewHarness(t, true, map[string]string{"a.txt": "1\n"})
	h.params.Definition.Tools = []string{probeName, tool.WriteName}
	quickRun(t, c)
	wantPending(t, c, false)
	return h, c
}

// quickRun is another process's run that starts and ends without changing anything.
func quickRun(t *testing.T, c *tool.Changes) {
	t.Helper()
	r, err := c.Store.BeginRun(context.Background(), c.Root)
	if err == nil {
		err = c.Store.EndRun(context.Background(), r)
	}
	if err != nil {
		t.Error(err)
	}
}

func markerPath(c *tool.Changes) string {
	return filepath.Join(c.Store.Dir(c.Root), pendingMarker)
}

// wantPending does not stop the test, so tools may call it from their goroutine.
func wantPending(t *testing.T, c *tool.Changes, want bool) {
	t.Helper()
	if _, err := os.Stat(markerPath(c)); (err == nil) != want {
		t.Errorf("marker: %v, want set %v", err, want)
	}
}

func treeOf(t *testing.T, c *tool.Changes) string {
	t.Helper()
	tree, err := c.Store.Take(context.Background(), c.Root)
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

// wantAbsorbed edits a file outside any run, then checks whether the next run accepts it.
func wantAbsorbed(t *testing.T, h *harness, c *tool.Changes, want bool) {
	t.Helper()
	writeFiles(t, h.dir, map[string]string{"outside.txt": "mine\n"})
	h.srv.Enqueue(llmtest.TextReply("ok"))
	runGate(t, h, "ok")
	if got := baselineOf(t, c) == treeOf(t, c); got != want {
		t.Fatalf("absorbed %v, want %v", got, want)
	}
}

// listedFiles are the status lines of the reviewer's last changes result.
func listedFiles(t *testing.T, h *harness) []string {
	t.Helper()
	reqs := requestsFor(h, reviewerModel)
	msgs := toolMessages(t, reqs[len(reqs)-1])
	list, _, _ := strings.Cut(msgs[len(msgs)-1].Content, "\n\n")
	return strings.Split(strings.TrimSpace(list), "\n")[1:]
}

func TestOutsideChangesAreAbsorbed(t *testing.T) {
	h, c := newAbsorbHarness(t)
	writeFiles(t, h.dir, map[string]string{"a.txt": "formatted\n", "pulled.txt": "x\n"})
	h.srv.Route(llmtest.ByModel(reviewerModel), changesCall("r1", ""), llmtest.TextReply("fine"))
	h.srv.Enqueue(writeReply("w1", "agent.txt"), reviewerCall("p1"), llmtest.TextReply("done"))
	runGate(t, h, "done")
	if got := listedFiles(t, h); !slices.Equal(got, []string{"added agent.txt"}) {
		t.Fatalf("listed %q", got)
	}
	// The complete review left nothing pending.
	wantAbsorbed(t, h, c, true)
}

func TestUnreviewedRunCarriesOver(t *testing.T) {
	h, _ := newAbsorbHarness(t)
	h.srv.Enqueue(writeReply("w1", "first.txt"), llmtest.TextReply("done"))
	runGate(t, h, "done")
	h.srv.Route(llmtest.ByModel(reviewerModel), changesCall("r1", ""), llmtest.TextReply("fine"))
	h.srv.Enqueue(writeReply("w2", "second.txt"), reviewerCall("p1"), llmtest.TextReply("done"))
	runGate(t, h, "done")
	if got := listedFiles(t, h); !slices.Equal(got, []string{"added first.txt", "added second.txt"}) {
		t.Fatalf("listed %q", got)
	}
}

func TestRunWithoutChangesStaysClean(t *testing.T) {
	h, c := newAbsorbHarness(t)
	h.srv.Enqueue(llmtest.TextReply("hi"))
	runGate(t, h, "hi")
	wantAbsorbed(t, h, c, true)
}

func TestStoppedRunLeavesChangesPending(t *testing.T) {
	t.Run("cancelled", func(t *testing.T) {
		h, c := newAbsorbHarness(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		h.probe.onStart = func(string) { cancel() }
		h.srv.Enqueue(writeReply("w1", "agent.txt"), llmtest.ToolReply(probeCall("c1", "stop", 0)))
		if _, err := h.run(ctx); !errors.Is(err, context.Canceled) {
			t.Fatalf("err %v", err)
		}
		wantAbsorbed(t, h, c, false)
	})
	t.Run("failed", func(t *testing.T) {
		h, c := newAbsorbHarness(t)
		h.srv.Enqueue(writeReply("w1", "agent.txt"), llmtest.Status(http.StatusBadRequest, nil, `{"error":"bad"}`))
		if _, err := h.run(context.Background()); err == nil {
			t.Fatal("the run did not fail")
		}
		wantAbsorbed(t, h, c, false)
	})
}

// A run cancelled before its snapshot changed nothing, so it must not mark the project.
func TestRunCancelledAtStartStaysClean(t *testing.T) {
	h, c := newAbsorbHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	writeFiles(t, h.dir, map[string]string{"a.txt": "mine\n"})
	if _, err := h.run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v", err)
	}
	if c.Store.Disabled() != nil || len(warningsOf(h)) != 0 {
		t.Fatalf("disabled %v, warnings %q", c.Store.Disabled(), warningsOf(h))
	}
	wantAbsorbed(t, h, c, true)
}

func TestRunCancelledWithoutChangesEndsClean(t *testing.T) {
	h, c := newAbsorbHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.probe.onStart = func(string) {
		wantPending(t, c, true)
		cancel()
	}
	h.srv.Enqueue(llmtest.ToolReply(probeCall("c1", "stop", 0)))
	if _, err := h.run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v", err)
	}
	wantPending(t, c, false)
}

// Another process holds the store lock past the short end timeout of a cancelled run. With
// the full timeout the store would report a failure, which turns tracking off. The run also
// has a pinned tree, whose release shares that short timeout.
func TestCancelledRunGivesUpOnBusyStore(t *testing.T) {
	h, c := newAbsorbHarness(t)
	h.params.Definition.Tools = append(h.params.Definition.Tools, tool.ChangesName)
	var cancelledAt time.Time
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	storeLock, err := os.OpenFile(filepath.Join(c.Store.Dir(c.Root), storeLockFile), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = storeLock.Close() }()
	h.probe.onStart = func(string) {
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
	wantPending(t, c, true)
	if c.Store.Disabled() != nil || len(warningsOf(h)) != 0 {
		t.Fatalf("disabled %v, warnings %q", c.Store.Disabled(), warningsOf(h))
	}
	if err := syscall.Flock(int(storeLock.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	// Clears the marker only if the cancelled run released its hold.
	quickRun(t, c)
	wantPending(t, c, false)
}

func TestTrackingOffDuringRunReleasesHold(t *testing.T) {
	h, c := newAbsorbHarness(t)
	h.probe.onStart = func(string) { c.Store.Disable(errors.New("broken")) }
	h.srv.Enqueue(llmtest.ToolReply(probeCall("c1", "off", 0)), llmtest.TextReply("done"))
	runGate(t, h, "done")
	wantPending(t, c, true)
	quickRun(t, c)
	wantPending(t, c, false)
}

func TestTrackingOffRunStartMarksProject(t *testing.T) {
	h, c := newAbsorbHarness(t)
	c.Store.Disable(errors.New("broken"))
	h.srv.Enqueue(llmtest.TextReply("hi"))
	runGate(t, h, "hi")
	wantPending(t, c, true)
}

// The nudge continues the same run: one hold from the start to the end, taken once (a second
// one would keep the marker at the end) and not given up when the gate fires.
func TestInteractiveRunHoldsThroughNudge(t *testing.T) {
	h, c := newAbsorbHarness(t)
	h.params.Interactive = true
	writeFiles(t, h.dir, map[string]string{"a.txt": "formatted\n"})
	h.probe.onStart = func(string) {
		quickRun(t, c)
		wantPending(t, c, true)
	}
	h.srv.Route(llmtest.ByModel(reviewerModel), changesCall("r1", ""), llmtest.TextReply("fine"))
	h.srv.Enqueue(writeReply("w1", "agent.txt"), llmtest.TextReply("done"), reviewerCall("p1"),
		llmtest.ToolReply(probeCall("c1", "after", 0)), llmtest.TextReply("final"))
	runGate(t, h, "final")
	if len(nudges(h)) != 1 || len(h.probe.started) != 1 {
		t.Fatalf("nudges %d, probes %d", len(nudges(h)), len(h.probe.started))
	}
	if got := listedFiles(t, h); !slices.Equal(got, []string{"added agent.txt"}) {
		t.Fatalf("listed %q", got)
	}
	wantPending(t, c, false)
	wantAbsorbed(t, h, c, true)
}

func TestInteractiveRunIgnoringNudgeStaysPending(t *testing.T) {
	h, c := newAbsorbHarness(t)
	h.params.Interactive = true
	h.srv.Enqueue(writeReply("w1", "agent.txt"), llmtest.TextReply("done"), llmtest.TextReply("still done"))
	runGate(t, h, "still done")
	if len(nudges(h)) != 1 {
		t.Fatalf("nudges %d", len(nudges(h)))
	}
	wantPending(t, c, true)
	wantAbsorbed(t, h, c, false)
}

func TestMarkReviewedClearsPending(t *testing.T) {
	h, c := newAbsorbHarness(t)
	h.srv.Enqueue(writeReply("w1", "agent.txt"), llmtest.TextReply("done"))
	runGate(t, h, "done")
	if n, err := MarkReviewed(context.Background(), h.params.Tools); n != 1 || err != nil {
		t.Fatalf("marked %d %v", n, err)
	}
	wantAbsorbed(t, h, c, true)
}

// The subagent starts while the marker is clear, so only the top-level rule keeps it from
// absorbing the parent's write.
func TestSubagentDoesNotAbsorb(t *testing.T) {
	h, c := newAbsorbHarness(t)
	base := baselineOf(t, c)
	h.probe.onStart = func(string) {
		if err := os.Remove(markerPath(c)); err != nil {
			t.Error(err)
		}
	}
	h.params.Catalog.Agents["helper"] = Definition{Name: "helper", Description: "helps", Prompt: "help", Model: "fake/model-h"}
	h.params.Definition.Callable = append(h.params.Definition.Callable, "helper")
	h.srv.Route(llmtest.ByModel("model-h"), llmtest.TextReply("helped"))
	h.srv.Enqueue(llmtest.ToolReply(probeCall("c1", "clear", 0)), writeReply("w1", "agent.txt"),
		llmtest.ToolReply(agentCall("p1", "helper", "look", "")), llmtest.TextReply("done"))
	runGate(t, h, "done")
	if got := baselineOf(t, c); got != base {
		t.Fatalf("baseline moved to %s", got)
	}
	wantAbsorbed(t, h, c, false)
}
