package tool

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// procDeadline is generous so a loaded machine (race detector, repeated runs) cannot fail a test.
const procDeadline = 10 * time.Second

// addHungBrowser adds a chromium that ignores SIGTERM, as does its helper (an ignored signal is
// inherited), and creates ready once the helper's pid is written. The trap comes first so an early
// SIGTERM cannot end the script before the helper starts.
func addHungBrowser(t *testing.T, b browserDir) (pidFile, ready string) {
	t.Helper()
	pidFile, ready = filepath.Join(b.dir, "helper.pid"), filepath.Join(b.dir, "ready")
	script := fmt.Sprintf("#!/bin/sh\ntrap '' TERM\nsleep 30 &\necho $! > '%s'\n: > '%s'\nwait\n", pidFile, ready)
	if err := os.WriteFile(filepath.Join(b.dir, chromiumName), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return pidFile, ready
}

func waitFile(t *testing.T, path string, done <-chan Result) {
	t.Helper()
	deadline := time.After(procDeadline)
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		select {
		case res := <-done:
			t.Fatalf("returned before %s appeared: %+v", path, res)
		case <-deadline:
			t.Fatalf("%s did not appear", path)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// assertReaped checks that the helper whose pid is in pidFile is gone and no profile is left.
func assertReaped(t *testing.T, pidFile string) {
	t.Helper()
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(procDeadline)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			t.Fatalf("helper %d still running", pid)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if left, _ := filepath.Glob(filepath.Join(os.Getenv("TMPDIR"), browserProfilePattern)); len(left) > 0 {
		t.Fatalf("profile directories left behind: %q", left)
	}
}

func TestWebFetchHungBrowserKilled(t *testing.T) {
	b := newBrowserDir(t)
	pidFile, ready := addHungBrowser(t, b)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done, tl, args := make(chan Result, 1), b.tool(), fetchArgs(t, "http://127.0.0.1:1/", true)
	go func() { done <- tl.Run(ctx, Call{Args: args}) }()
	waitFile(t, ready, done)
	cancel()
	select {
	case res := <-done:
		if !res.IsError || !strings.Contains(res.Text, context.Canceled.Error()) {
			t.Fatalf("result %+v", res)
		}
	case <-time.After(procDeadline):
		t.Fatal("did not return after cancellation")
	}
	assertReaped(t, pidFile)
}

func TestWebFetchBrowserTimeoutRemovesProfile(t *testing.T) {
	b := newBrowserDir(t)
	pidFile, _ := addHungBrowser(t, b)
	tl := b.tool()
	tl.BrowserTimeout = time.Second
	start := time.Now()
	res := fetchWith(t, tl, "http://127.0.0.1:1/", true)
	if !res.IsError || !strings.Contains(res.Text, "timed out after 1s") {
		t.Fatalf("result %+v", res)
	}
	if d := time.Since(start); d > procDeadline {
		t.Fatalf("took %s", d)
	}
	assertReaped(t, pidFile)
}

// A helper that keeps the output pipe open after the browser exits is killed, and the output
// received is used with a note instead of passing for a clean run.
func TestWebFetchBrowserLeftoverChildReaped(t *testing.T) {
	b := newBrowserDir(t)
	pidFile := filepath.Join(b.dir, "helper.pid")
	b.add(chromiumName, fmt.Sprintf("sleep 30 &\necho $! > '%s'\necho '<p>rendered</p>'", pidFile))
	start := time.Now()
	res := fetchWith(t, b.tool(), "http://site.test/", true)
	want := "http://site.test/ (via chromium)\n\nrendered" + fmt.Sprintf(leftoverNote, chromiumName)
	if res.IsError || res.Text != want {
		t.Fatalf("result %+v", res)
	}
	if d := time.Since(start); d > procDeadline {
		t.Fatalf("took %s", d)
	}
	assertReaped(t, pidFile)
}
