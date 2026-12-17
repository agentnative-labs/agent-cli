package tui

import (
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestLoginWaitingRefusesHeldAttachmentSubmit(t *testing.T) {
	f := newFakeSignin("plan")
	clip, _ := threeImages(t)
	clip.gate = make(chan struct{})
	opts := f.options()
	opts.Clipboard, opts.ImageDir = clip, filepath.Join(t.TempDir(), "images")
	h := newHarnessWith(t, opts, nil, slowCall("c1"))
	h.send(keyCtrlVMsg)
	h.send(keyEnterMsg)
	if !h.m.attach.submitWhenReady {
		t.Fatal("submit not held for the attachment")
	}
	h.exec(h.m.loginCommand(""))
	h.loginStarted(f)
	close(clip.gate)
	h.settled()
	h.wantPrinted(signinWaiting)
	if h.m.running || len(h.srv.Requests()) != 0 || h.m.attach.submitWhenReady || h.m.input.Value() != "[Image #1]" {
		t.Fatalf("running %v, %d requests, held %v, input %q", h.m.running, len(h.srv.Requests()), h.m.attach.submitWhenReady, h.m.input.Value())
	}
	h.send(keyEscMsg)
	h.waitPrinted(signinCancelled)
}

func TestLoginWaitingLeavesFullScreenEsc(t *testing.T) {
	h := openFull(t, 80, 12)
	cancelled := 0
	h.m.signin.cancel = func() { cancelled++ }
	h.send(keyEscMsg)
	if h.m.full.on() || cancelled != 0 {
		t.Fatalf("viewing %q, login cancelled %d times", h.m.full.run, cancelled)
	}
}

func TestLoginWaitingLeavesCompletionMenuKeys(t *testing.T) {
	f := newFakeSignin("plan")
	h := signinHarness(t, f)
	h.submit(commandLogin)
	h.loginStarted(f)
	before := len(h.printed)
	h.typeText("/he")
	h.send(keyEnterMsg)
	if text := strings.Join(plainAll(h.printed[before:]), "\n"); !strings.Contains(text, helpShowHelp) || strings.Contains(text, signinWaiting) {
		t.Fatalf("enter on the menu printed:\n%s", text)
	}
	h.typeText("/he")
	h.send(keyEscMsg)
	if !h.m.signin.waiting() || h.m.menuOpen() {
		t.Fatalf("esc on the menu: waiting %v, menu open %v", h.m.signin.waiting(), h.m.menuOpen())
	}
	h.send(keyEscMsg)
	h.waitPrinted(signinCancelled)
}

func TestLogoutRunningRefusesSubmitAndLogin(t *testing.T) {
	f := newFakeSignin("plan")
	f.logoutGate = make(chan struct{})
	h := signinHarness(t, f)
	// Registered after the harness, so it runs first and the held logout cannot block its cleanup.
	release := sync.OnceFunc(func() { close(f.logoutGate) })
	t.Cleanup(release)
	h.submit(commandLogout)
	h.submit("hello")
	h.wantPrinted(signoutRunning)
	if h.m.running || len(h.srv.Requests()) != 0 {
		t.Fatal("a turn started during the logout")
	}
	h.m.input.Reset()
	before := len(h.printed)
	h.submit(commandLogin)
	if !slices.Contains(plainAll(h.printed[before:]), signoutRunning) || h.m.signin.waiting() {
		t.Fatalf("login during logout: %q", h.printed[before:])
	}
	h.m.input.Reset()
	release()
	h.waitPrinted(signoutLine)
	h.submit(commandLogin)
	h.loginStarted(f)
	h.send(keyEscMsg)
	h.waitPrinted(signinCancelled)
	h.submit("hello")
	h.waitSlowTool()
	h.send(keyEscMsg)
	h.until("turn end", h.idle)
}
