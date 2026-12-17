package tui

import (
	"context"
	"errors"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
)

// loginCommand starts the browser sign-in in a command; its lines are printed on ticks
// as they arrive, and the run guard keeps the program from exiting under a store write.
func (m *Model) loginCommand(arg string) tea.Cmd {
	name, refused := m.signinTarget(arg, m.signin.login != nil)
	if refused != nil {
		return m.printLines(refused)
	}
	ctx, cancel := context.WithCancel(m.ctx)
	m.signin.seq++
	m.signin.cancel, m.signin.lines = cancel, &loginBuffer{}
	seq, guard, login, lines := m.signin.seq, m.guard, m.signin.login, m.signin.lines
	run := func() tea.Msg {
		if !guard.begin() {
			return loginDoneMsg{seq: seq, err: context.Canceled}
		}
		defer guard.end()
		return loginDoneMsg{seq: seq, err: login(ctx, name, lines.push)}
	}
	return tea.Batch(run, m.loginTick())
}

func (m *Model) loginTick() tea.Cmd {
	seq := m.signin.seq
	return tea.Tick(tickInterval, func(time.Time) tea.Msg { return loginTickMsg{seq: seq} })
}

func (m *Model) logoutCommand(arg string) tea.Cmd {
	name, refused := m.signinTarget(arg, m.signin.logout != nil)
	if refused != nil {
		return m.printLines(refused)
	}
	ctx, guard, logout := m.ctx, m.guard, m.signin.logout
	// Until the result arrives the cached token source may still hand out the old token.
	m.signin.loggingOut = true
	return func() tea.Msg {
		if !guard.begin() {
			return logoutDoneMsg{err: context.Canceled}
		}
		defer guard.end()
		text, err := logout(ctx, name)
		return logoutDoneMsg{text: text, err: err}
	}
}

// signinUpdate takes the sign-in messages and the keys of a waiting login; ok is false for
// anything else. The full-screen view, the list focus and the completion menu keep their keys.
func (m *Model) signinUpdate(msg tea.Msg) (tea.Cmd, bool) {
	switch msg := msg.(type) {
	case signinMsg:
		return m.onSignin(msg), true
	case tea.KeyPressMsg:
		if m.full.on() || m.focusList || m.menuOpen() {
			return nil, false
		}
		return m.loginKey(msg)
	}
	return nil, false
}

func (m *Model) onSignin(msg signinMsg) tea.Cmd {
	switch msg := msg.(type) {
	case loginTickMsg:
		if msg.seq != m.signin.seq || !m.signin.waiting() {
			return nil
		}
		return tea.Batch(m.printLines(loginLines(m.signin.lines.drain())), m.loginTick())
	case loginDoneMsg:
		if msg.seq != m.signin.seq {
			return nil
		}
		// Drained once more: the last lines may have arrived after the last tick.
		lines := loginLines(m.signin.lines.drain())
		m.cancelLogin()
		switch {
		case errors.Is(msg.err, context.Canceled):
			lines = append(lines, notice(signinCancelled)...)
		case msg.err != nil:
			lines = append(lines, styleWarning.Render(warningPrefix+signinFailed+sanitize(msg.err.Error())))
		}
		return m.printLines(lines)
	case logoutDoneMsg:
		m.signin.loggingOut = false
		var lines []string
		if text := strings.TrimRight(msg.text, newline); text != "" {
			lines = loginLines(strings.Split(text, newline))
		}
		if msg.err != nil {
			lines = append(lines, styleWarning.Render(warningPrefix+signoutFailed+sanitize(msg.err.Error())))
		}
		return m.printLines(lines)
	}
	return nil
}

// loginLines are printed plain and unwrapped, so the authorization URL stays one
// logical line the terminal can copy whole.
func loginLines(lines []string) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = sanitize(l)
	}
	return out
}

// loginKey makes esc cancel a waiting login; submit refuses the messages meanwhile.
func (m *Model) loginKey(msg tea.KeyPressMsg) (tea.Cmd, bool) {
	if !m.signin.waiting() || msg.String() != keyEsc {
		return nil, false
	}
	m.signin.cancel()
	return nil, true
}

// cancelLogin ends a waiting login; the store is written only after the browser returned.
func (m *Model) cancelLogin() {
	if m.signin.cancel != nil {
		m.signin.cancel()
		m.signin.cancel = nil
	}
}
