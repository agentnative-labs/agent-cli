package tool

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

const promptly = 5 * time.Second

func TestOutlineCancelledDuringHangingProbeReturnsPromptlyAndSearchesAgain(t *testing.T) {
	e := newFake(t, fakeCtags{out: tagLine("Go", "func", "f", 1, "")})
	e.source(t, "a.go", 1)
	hang := filepath.Join(e.dir, "hangprobe")
	writeTestFile(t, hang, "")
	ctx, cancel := context.WithCancel(context.Background())
	// Cancel only once the probe runs: the first start of a fresh script can take long.
	go func() {
		for deadline := time.Now().Add(promptly); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if _, err := os.Stat(filepath.Join(e.dir, "versions")); err == nil {
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	res := e.tool.Run(ctx, Call{Args: []byte(`{"path":"a.go"}`)})
	if !res.IsError || !strings.Contains(res.Text, context.Canceled.Error()) || time.Since(start) > promptly {
		t.Fatalf("result %+v after %s", res, time.Since(start))
	}
	if err := os.Remove(hang); err != nil {
		t.Fatal(err)
	}
	if res := e.run(t, "a.go"); res.IsError {
		t.Fatalf("second call: %s", res.Text)
	}
	if got := strings.Count(e.read(t, "versions"), "x"); got != 2 {
		t.Fatalf("version check ran %d times, want 2 (the cut short search is not remembered): %q", got, e.read(t, "versions"))
	}
}

func TestOutlineWaiterStopsWithItsOwnContext(t *testing.T) {
	e := newFake(t, fakeCtags{})
	e.source(t, "a.go", 1)
	writeTestFile(t, filepath.Join(e.dir, "hangprobe"), "")
	leader, stopLeader := context.WithCancel(context.Background())
	finished := make(chan struct{})
	defer func() {
		stopLeader()
		<-finished
	}()
	go func() {
		e.tool.Run(leader, Call{Args: []byte(`{"path":"a.go"}`)})
		close(finished)
	}()
	time.Sleep(200 * time.Millisecond)
	waiter, stopWaiter := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer stopWaiter()
	start := time.Now()
	res := e.tool.Run(waiter, Call{Args: []byte(`{"path":"a.go"}`)})
	if !res.IsError || time.Since(start) > promptly {
		t.Fatalf("result %+v after %s", res, time.Since(start))
	}
}

func TestOutlineConcurrentFirstCallsSearchOnce(t *testing.T) {
	e := newFake(t, fakeCtags{out: tagLine("Go", "func", "f", 1, "")})
	e.source(t, "a.go", 1)
	var wg sync.WaitGroup
	results := make([]Result, 8)
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = e.tool.Run(context.Background(), Call{Args: []byte(`{"path":"a.go"}`)})
		}()
	}
	wg.Wait()
	for _, res := range results {
		if res.IsError {
			t.Fatal(res.Text)
		}
	}
	if got := strings.Count(e.read(t, "versions"), "x"); got != 1 {
		t.Fatalf("version check ran %d times", got)
	}
}

func TestOutlineRejectsAFifoWithoutBlocking(t *testing.T) {
	e := newFake(t, fakeCtags{})
	if err := syscall.Mkfifo(filepath.Join(e.dir, "pipe.go"), 0o600); err != nil {
		t.Skip(err)
	}
	done := make(chan Result, 1)
	go func() { done <- e.run(t, "pipe.go") }()
	select {
	case res := <-done:
		if !res.IsError || !strings.Contains(res.Text, "not a regular file") {
			t.Fatalf("result %+v", res)
		}
	case <-time.After(promptly):
		t.Fatal("outline blocked on a FIFO")
	}
}

func TestOutlineReadsAFileWithoutTrailingNewline(t *testing.T) {
	e := newFake(t, fakeCtags{out: tagLine("Go", "func", "f", 1, "")})
	writeTestFile(t, filepath.Join(e.dir, "a.go"), "x\ny\nz")
	res := e.run(t, "a.go")
	if res.IsError || !strings.HasPrefix(res.Text, "a.go (Go, 3 lines, 1 symbols)\n1-~3  func f\n") {
		t.Fatalf("result %+v", res)
	}
}
