package snapshot

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime/debug"
	"syscall"
	"testing"
	"time"
)

func isPending(t *testing.T, s *Store, root string) bool {
	t.Helper()
	_, err := os.Stat(filepath.Join(s.Dir(root), pendingName))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return err == nil
}

// begin starts a run that is still live when the test ends unless the test ends it.
func begin(t *testing.T, s *Store, root string) *Run {
	t.Helper()
	r, err := s.BeginRun(context.Background(), root)
	if err != nil || !isPending(t, s, root) {
		t.Fatalf("begin: %v, pending %v", err, isPending(t, s, root))
	}
	// Also keeps the file reachable, so the garbage collector cannot close it early.
	t.Cleanup(r.Release)
	return r
}

func end(t *testing.T, s *Store, r *Run, wantPending bool) {
	t.Helper()
	if err := s.EndRun(context.Background(), r); err != nil || isPending(t, s, r.root) != wantPending {
		t.Fatalf("end: %v, pending %v, want %v", err, isPending(t, s, r.root), wantPending)
	}
}

func wantBaseline(t *testing.T, s *Store, root, want string) {
	t.Helper()
	if got, ok, err := s.Baseline(context.Background(), root); got != want || !ok || err != nil {
		t.Fatalf("baseline %s %v %v, want %s", got, ok, err, want)
	}
}

// accept checks the number of accepted files and that the current tree is the baseline.
func accept(t *testing.T, s *Store, root string, wantFiles int, wantPending bool) {
	t.Helper()
	n, err := s.Accept(context.Background(), root)
	if n != wantFiles || err != nil || isPending(t, s, root) != wantPending {
		t.Fatalf("accept: %d files, %v, pending %v", n, err, isPending(t, s, root))
	}
	wantBaseline(t, s, root, take(t, s, root))
}

func TestRunMarkerDecidesAbsorption(t *testing.T) {
	s, root := newStore(t)
	writeFile(t, root, "a", "1")
	first := begin(t, s, root)
	wantBaseline(t, s, root, first.Tree)
	end(t, s, first, false)

	writeFile(t, root, "a", "outside")
	second := begin(t, s, root)
	if second.Tree == first.Tree {
		t.Fatal("the outside change is not in the snapshot")
	}
	wantBaseline(t, s, root, second.Tree)

	writeFile(t, root, "a", "agent")
	end(t, s, second, true)
	third := begin(t, s, root)
	wantBaseline(t, s, root, second.Tree)
	end(t, s, third, true)
	accept(t, s, root, 1, false)
}

// All runs here belong to one process, so this also proves that holds on separately opened
// files count separately.
func TestMarkerStaysWhileARunIsLive(t *testing.T) {
	s, root := newStore(t)
	writeFile(t, root, "a", "1")
	a := begin(t, s, root)
	end(t, s, begin(t, s, root), true)

	writeFile(t, root, "a", "agent")
	c := begin(t, s, root)
	wantBaseline(t, s, root, a.Tree)
	end(t, s, c, true)

	writeFile(t, root, "a", "1")
	end(t, s, a, false)
}

func TestAcceptKeepsMarkerOfLiveRun(t *testing.T) {
	s, root := newStore(t)
	writeFile(t, root, "a", "1")
	live := begin(t, s, root)
	writeFile(t, root, "a", "agent")
	accept(t, s, root, 1, true)
	end(t, s, live, false)
}

func TestKilledRunIsNotLive(t *testing.T) {
	s, root := newStore(t)
	killed := begin(t, s, root)
	// What the kernel does when the process dies.
	if err := killed.live.Close(); err != nil {
		t.Fatal(err)
	}
	end(t, s, begin(t, s, root), false)
}

func TestEndRunFailureReleasesHold(t *testing.T) {
	s, root := newStore(t)
	r := begin(t, s, root)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.EndRun(ctx, r); !errors.Is(err, context.Canceled) || !isPending(t, s, root) {
		t.Fatalf("end: %v, pending %v", err, isPending(t, s, root))
	}
	end(t, s, begin(t, s, root), false)
}

func TestFailedBeginRunLeavesMarker(t *testing.T) {
	cases := []struct {
		name string
		want error
		// breakStore makes the next BeginRun fail and returns the repair.
		breakStore func(t *testing.T, s *Store, root string) func()
	}{
		{"snapshot fails", ErrTooManyFiles, func(_ *testing.T, s *Store, _ string) func() {
			s.MaxFiles = 1
			return func() { s.MaxFiles = 0 }
		}},
		{"lock wait times out", ErrTimeout, func(t *testing.T, s *Store, root string) func() {
			unlock, err := lock(context.Background(), s.Dir(root))
			if err != nil {
				t.Fatal(err)
			}
			s.Timeout = 2 * lockPoll
			return func() { unlock(); s.Timeout = 0 }
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, root := newStore(t)
			writeFile(t, root, "a", "1")
			writeFile(t, root, "b", "1")
			first := begin(t, s, root)
			end(t, s, first, false)

			repair := tc.breakStore(t, s, root)
			if r, err := s.BeginRun(context.Background(), root); r != nil || !errors.Is(err, tc.want) || !isPending(t, s, root) {
				t.Fatalf("begin: %+v %v, pending %v", r, err, isPending(t, s, root))
			}
			repair()
			writeFile(t, root, "a", "untracked agent work")
			next := begin(t, s, root)
			wantBaseline(t, s, root, first.Tree)
			// The marker goes away again with the next clean end.
			writeFile(t, root, "a", "1")
			end(t, s, next, false)
		})
	}
}

// A directory in the marker's place fails BeginRun at its last step, after the hold is taken.
func TestBeginRunFailingAfterHoldReleasesIt(t *testing.T) {
	// A collection would close the dropped lock file and hide a missing release.
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	s, root := newStore(t)
	writeFile(t, root, "a", "1")
	end(t, s, begin(t, s, root), false)
	marker := filepath.Join(s.Dir(root), pendingName)
	if err := os.Mkdir(marker, dirMode); err != nil {
		t.Fatal(err)
	}
	if r, err := s.BeginRun(context.Background(), root); r != nil || !errors.Is(err, syscall.EISDIR) {
		t.Fatalf("begin: %+v %v", r, err)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	end(t, s, begin(t, s, root), false)
}

func TestFailedFirstBeginRunCreatesMarker(t *testing.T) {
	s, root := newStore(t)
	s.Git = filepath.Join(root, "no-git")
	if _, err := s.BeginRun(context.Background(), root); !errors.Is(err, ErrGitMissing) || !isPending(t, s, root) {
		t.Fatalf("begin: %v, pending %v", err, isPending(t, s, root))
	}
}

func TestCancelledBeginRunLeavesNoMarker(t *testing.T) {
	s, root := newStore(t)
	unlock, err := lock(context.Background(), s.Dir(root))
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(lockPoll, cancel)
	if _, err := s.BeginRun(ctx, root); !errors.Is(err, context.Canceled) || isPending(t, s, root) {
		t.Fatalf("begin: %v, pending %v", err, isPending(t, s, root))
	}
}
