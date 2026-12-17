package tui

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
)

const (
	signinURL     = "https://auth.example.com/authorize?client_id=c&state=s&redirect_uri=http%3A%2F%2F127.0.0.1%3A1%2Fcb"
	signedInLine  = "Signed in to Plan as me@example.com."
	signoutLine   = "plan: signed out"
	escapedLine   = "model \x1b[31mred\x1b[0m"
	sanitisedLine = "model [31mred[0m"
)

// fakeSignin stands in for the chat start-up's sign-in hooks.
type fakeSignin struct {
	providers []string
	started   chan string
	release   chan struct{}
	cancelled chan struct{}
	logoutErr error
	// logoutGate, when set, holds every logout until it is closed.
	logoutGate chan struct{}

	mu      sync.Mutex
	logouts []string
}

func newFakeSignin(providers ...string) *fakeSignin {
	return &fakeSignin{providers: providers, started: make(chan string, 4), release: make(chan struct{}), cancelled: make(chan struct{})}
}

func (f *fakeSignin) options() Options {
	return Options{Header: []string{"header"}, SigninProviders: func() []string { return f.providers }, Login: f.login, Logout: f.logout}
}

func (f *fakeSignin) login(ctx context.Context, provider string, out func(string)) error {
	f.started <- provider
	out("Continue with Plan")
	out(signinURL)
	select {
	case <-f.release:
		out("")
		out(signedInLine)
		out(escapedLine)
		return nil
	case <-ctx.Done():
		close(f.cancelled)
		return ctx.Err()
	}
}

func (f *fakeSignin) logout(_ context.Context, provider string) (string, error) {
	f.mu.Lock()
	f.logouts = append(f.logouts, provider)
	f.mu.Unlock()
	if f.logoutGate != nil {
		<-f.logoutGate
	}
	if f.logoutErr != nil {
		return "", f.logoutErr
	}
	return provider + ": signed out\n", nil
}

func signinHarness(t *testing.T, f *fakeSignin) *harness {
	t.Helper()
	return newHarnessWith(t, f.options(), nil, slowCall("c1"))
}

func (h *harness) printedPlain() string { return strings.Join(plainAll(h.printed), "\n") }

// loginStarted pumps the commands until the fake login runs and returns its provider.
func (h *harness) loginStarted(f *fakeSignin) string {
	h.t.Helper()
	h.until("login start", func() bool { return len(f.started) > 0 })
	return <-f.started
}

func (h *harness) waitPrinted(want string) {
	h.t.Helper()
	h.until(want, func() bool { return slices.Contains(plainAll(h.printed), want) })
}

func TestLoginProviderChoice(t *testing.T) {
	h := signinHarness(t, newFakeSignin())
	h.submit(commandLogin)
	h.wantPrinted(signinNone)

	f := newFakeSignin("plan", "work")
	h = signinHarness(t, f)
	h.submit(commandLogin)
	h.wantPrinted("several providers sign in; name one: plan, work")
	h.submit(commandLogin + " nope")
	h.wantPrinted(`provider "nope" does not sign in; sign-in providers: plan, work`)
	if len(f.started) != 0 || h.m.signin.waiting() {
		t.Fatal("a login started")
	}
	h.submit(commandLogin + " work")
	if got := h.loginStarted(f); got != "work" {
		t.Fatalf("login for %q", got)
	}
	h.send(keyEscMsg)
	h.waitPrinted(signinCancelled)

	f = newFakeSignin("plan")
	h = signinHarness(t, f)
	h.submit(commandLogin)
	if got := h.loginStarted(f); got != "plan" {
		t.Fatalf("login for %q", got)
	}
	close(f.release)
	h.waitPrinted(signedInLine)
}

func TestLoginLinesInOrderAndSanitised(t *testing.T) {
	f := newFakeSignin("plan")
	h := signinHarness(t, f)
	h.submit(commandLogin)
	h.waitPrinted(signinURL)
	close(f.release)
	h.until("login done", func() bool { return !h.m.signin.waiting() })
	shown := plainAll(h.printed)
	order := []int{slices.Index(shown, "Continue with Plan"), slices.Index(shown, signinURL), slices.Index(shown, signedInLine), slices.Index(shown, sanitisedLine)}
	if !slices.IsSorted(order) || order[0] < 0 {
		t.Fatalf("order %v in %q", order, h.printed)
	}
	// The URL is one printed line, exactly as produced, with no styling inside it.
	if !slices.Contains(h.printed, signinURL) {
		t.Fatalf("URL not printed verbatim: %q", h.printed)
	}
	if strings.Contains(strings.Join(h.printed, "\n"), "\x1b[31m") {
		t.Fatalf("escape sequence printed: %q", h.printed)
	}
}

func TestLoginEscCancels(t *testing.T) {
	f := newFakeSignin("plan")
	h := signinHarness(t, f)
	h.submit(commandLogin)
	h.loginStarted(f)
	h.send(keyEscMsg)
	<-f.cancelled
	h.waitPrinted(signinCancelled)
	if h.m.signin.waiting() || strings.Contains(h.printedPlain(), signedInLine) {
		t.Fatalf("state after cancel: %q", h.printed)
	}
}

func TestLoginWaitingRefusesMessagesAndSignin(t *testing.T) {
	f := newFakeSignin("plan")
	h := signinHarness(t, f)
	h.submit(commandLogin)
	h.loginStarted(f)
	h.submit("hello")
	h.wantPrinted(signinWaiting)
	if h.m.running || len(h.srv.Requests()) != 0 || h.m.input.Value() != "hello" {
		t.Fatalf("message sent: running %v input %q", h.m.running, h.m.input.Value())
	}
	h.m.input.Reset()
	before := len(h.printed)
	h.submit(commandLogout)
	if !slices.Contains(plainAll(h.printed[before:]), signinWaiting) || len(f.logouts) != 0 {
		t.Fatalf("logout during login: %q", h.printed[before:])
	}
	h.m.input.Reset()
	h.submit(commandHelp)
	if !strings.Contains(h.printedPlain(), helpShowHelp) {
		t.Fatalf("/help did not run while waiting: %q", h.printed)
	}
	h.send(keyEscMsg)
	h.waitPrinted(signinCancelled)
}

func TestLoginCtrlCQuitsAndCancels(t *testing.T) {
	f := newFakeSignin("plan")
	h := signinHarness(t, f)
	h.submit(commandLogin)
	h.loginStarted(f)
	h.send(keyCtrlCMsg)
	<-f.cancelled
	h.until("quit", func() bool { return h.quit })
}

func TestSigninRefusedDuringTurn(t *testing.T) {
	f := newFakeSignin("plan")
	h := signinHarness(t, f)
	h.submit("work")
	h.waitSlowTool()
	h.submit(commandLogin)
	h.wantPrinted("/login waits until the turn has finished")
	h.m.input.Reset()
	h.submit(commandLogout + " plan")
	h.wantPrinted("/logout waits until the turn has finished")
	if len(f.started) != 0 || len(f.logouts) != 0 {
		t.Fatal("sign-in ran during a turn")
	}
	h.m.input.Reset()
	h.send(keyEscMsg)
	h.until("turn end", h.idle)
}

func TestLogoutCommand(t *testing.T) {
	f := newFakeSignin("plan", "work")
	h := signinHarness(t, f)
	h.submit(commandLogout + " plan")
	h.waitPrinted(signoutLine)
	f.logoutErr = errors.New("store \x1b[2Jlocked")
	h.submit(commandLogout + " work")
	h.waitPrinted(warningPrefix + signoutFailed + "store [2Jlocked")
	if h.m.signin.loggingOut {
		t.Fatal("still signing out after the failed result")
	}
	if strings.Contains(strings.Join(h.printed, "\n"), "\x1b[2J") {
		t.Fatal("escape sequence printed")
	}
}

func TestSigninCompletionAndHelp(t *testing.T) {
	h := signinHarness(t, newFakeSignin("plan", "work"))
	h.typeText("/log")
	if got := menuLabels(h); !slices.Equal(got, []string{commandLogin + helpSigninArg, commandLogout + helpSigninArg}) {
		t.Fatalf("commands %q", got)
	}
	h.m.input.Reset()
	h.typeText(commandLogout + " w")
	if got := menuLabels(h); !slices.Equal(got, []string{"work"}) {
		t.Fatalf("names %q", got)
	}
	help := strings.Join(plainAll(helpLines()), "\n")
	for _, want := range []string{commandLogin + helpSigninArg, commandLogout + helpSigninArg, helpLogin, helpLogout} {
		if !strings.Contains(help, want) {
			t.Fatalf("help lacks %q", want)
		}
	}
}

func TestSigninWithoutHooks(t *testing.T) {
	h := newHarness(t)
	h.submit(commandLogin)
	h.wantPrinted(signinUnavailable)
	h.submit(commandLogout + " plan")
	if n := strings.Count(h.printedPlain(), signinUnavailable); n != 2 {
		t.Fatalf("%d notices in %q", n, h.printed)
	}
	h.typeText(commandLogin + " ")
	if got := menuLabels(h); got != nil {
		t.Fatalf("names %q", got)
	}
}
