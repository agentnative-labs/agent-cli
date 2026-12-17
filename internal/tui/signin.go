package tui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"

	tea "charm.land/bubbletea/v2"
)

const (
	commandLogin  = "/login"
	commandLogout = "/logout"
	helpSigninArg = " [PROVIDER]"
	helpLogin     = "sign in to a subscription provider in the browser"
	helpLogout    = "sign out of a subscription provider"

	signinUnavailable = "sign-in is not available in this chat"
	signinNone        = "no provider in the config signs in"
	signinChoose      = "several providers sign in; name one: %s"
	signinUnknown     = "provider %q does not sign in; sign-in providers: %s"
	signinDuringTurn  = "%s waits until the turn has finished"
	signinWaiting     = "a sign-in is waiting in the browser; esc cancels it"
	signoutRunning    = "a sign-out is running"
	signinCancelled   = "sign-in cancelled; no tokens were stored"
	signinFailed      = "sign-in failed: "
	signoutFailed     = "sign-out failed: "
	signinListSep     = ", "
)

// signinState holds the hooks from Options and the waiting /login, if any: cancel is set
// while it waits for the browser. loggingOut is set while a /logout runs.
type signinState struct {
	providers  func() []string
	login      func(ctx context.Context, provider string, out func(line string)) error
	logout     func(ctx context.Context, provider string) (string, error)
	cancel     context.CancelFunc
	lines      *loginBuffer
	seq        int
	loggingOut bool
}

// loginBuffer collects the login's lines; ticks drain it like the run events (eventBuffer),
// so nothing depends on Program.Send.
type loginBuffer struct {
	mu    sync.Mutex
	lines []string
}

func (b *loginBuffer) push(line string) {
	b.mu.Lock()
	b.lines = append(b.lines, line)
	b.mu.Unlock()
}

func (b *loginBuffer) drain() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := b.lines
	b.lines = nil
	return out
}

// signinMsg marks the messages of /login and /logout, so update routes them in one case.
type signinMsg interface{ signinMsg() }

type (
	loginTickMsg struct{ seq int }
	loginDoneMsg struct {
		seq int
		err error
	}
	logoutDoneMsg struct {
		text string
		err  error
	}
)

func (loginTickMsg) signinMsg()  {}
func (loginDoneMsg) signinMsg()  {}
func (logoutDoneMsg) signinMsg() {}

func (s *signinState) waiting() bool { return s.cancel != nil }

// busyNotice is the notice for a message or sign-in command refused while a login waits or
// a logout runs, else nil.
func (s *signinState) busyNotice() []string {
	switch {
	case s.waiting():
		return notice(signinWaiting)
	case s.loggingOut:
		return notice(signoutRunning)
	}
	return nil
}

// signinArg accepts command alone or followed by exactly one name, like agentArg.
func signinArg(text, command string) (string, bool) {
	if text == command {
		return "", true
	}
	rest, ok := strings.CutPrefix(text, command+argSep)
	name := strings.TrimSpace(rest)
	return name, ok && !strings.ContainsAny(name, " \t\n")
}

func isSigninCommand(text string) bool {
	_, login := signinArg(text, commandLogin)
	_, logout := signinArg(text, commandLogout)
	return login || logout
}

func notice(text string) []string { return []string{dim.Render(sanitize(text))} }

// signinRefusal is the notice for a sign-in or /model command that cannot run now, else nil:
// a model change must not race a turn, and a login or logout works with the current config.
func (m *Model) signinRefusal(text string) []string {
	if !isSigninCommand(text) && !isModelCommand(text) {
		return nil
	}
	if m.running {
		word, _, _ := strings.Cut(text, argSep)
		return notice(fmt.Sprintf(signinDuringTurn, word))
	}
	return m.signin.busyNotice()
}

func (m *Model) signinCommand(text string) tea.Cmd {
	if name, ok := signinArg(text, commandLogin); ok {
		return m.loginCommand(name)
	}
	name, _ := signinArg(text, commandLogout)
	return m.logoutCommand(name)
}

// signinNames are the sign-in providers of the current config; nil without the hook.
func (m *Model) signinNames() []string {
	if m.signin.providers == nil {
		return nil
	}
	return m.signin.providers()
}

// signinTarget resolves the optional provider argument; a non-nil notice means no target.
func (m *Model) signinTarget(arg string, available bool) (string, []string) {
	if !available || m.signin.providers == nil {
		return "", notice(signinUnavailable)
	}
	names := m.signinNames()
	switch {
	case arg != "" && slices.Contains(names, arg):
		return arg, nil
	case arg != "":
		return "", notice(fmt.Sprintf(signinUnknown, arg, strings.Join(names, signinListSep)))
	case len(names) == 1:
		return names[0], nil
	case len(names) == 0:
		return "", notice(signinNone)
	}
	return "", notice(fmt.Sprintf(signinChoose, strings.Join(names, signinListSep)))
}
