package main

import (
	"bytes"
	"context"
	"strings"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/config"
	"github.com/agentnative-labs/agent-cli/internal/subscription"
	"github.com/agentnative-labs/agent-cli/internal/tui"
)

// subscriptions is the process's token source cache; without a state directory there is
// no credential store, and runs of sign-in providers then fail with a clear error.
func (s signin) subscriptions() (*subscription.Sources, string, error) {
	stateDir, err := config.StateDir()
	if err != nil {
		return nil, "", err
	}
	return s.sources(stateDir), stateDir, nil
}

// chatSignin backs the chat's /login and /logout with the code of the login and logout
// commands, reading the config afresh each time so a live reload applies.
type chatSignin struct {
	s        signin
	loader   *agent.Loader
	stateDir string
	sources  *subscription.Sources
}

// withSignin wires the sign-in into a chat: the run params get the source cache and the
// options the hooks. Without a state directory both stay unset.
func withSignin(params *agent.RunParams, opts *tui.Options, s signin, loader *agent.Loader) {
	sources, stateDir, err := s.subscriptions()
	if err != nil {
		return
	}
	params.Subscriptions = sources
	c := chatSignin{s: s, loader: loader, stateDir: stateDir, sources: sources}
	opts.SigninProviders, opts.Login, opts.Logout = c.providers, c.login, c.logout
}

func (c chatSignin) providers() []string {
	cfg, err := c.loader.Config()
	if err != nil {
		return nil
	}
	return signinProviders(cfg, c.s.describe)
}

func (c chatSignin) target(name string) (target, error) {
	cfg, err := c.loader.Config()
	if err != nil {
		return target{}, err
	}
	name, desc, err := resolveTarget(cfg, name, c.s.describe)
	if err != nil {
		return target{}, err
	}
	return target{name: name, desc: desc, store: c.s.store(c.stateDir), stateDir: c.stateDir, provider: cfg.Providers[name]}, nil
}

// login forgets the cached source only after a sign-in that stored new tokens.
func (c chatSignin) login(ctx context.Context, provider string, out func(string)) error {
	t, err := c.target(provider)
	if err != nil {
		return err
	}
	w := &lineWriter{out: out}
	err = login(ctx, c.s, t, w, w)
	w.flush()
	if err == nil {
		c.sources.Forget(t.name)
	}
	return err
}

func (c chatSignin) logout(ctx context.Context, provider string) (string, error) {
	t, err := c.target(provider)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	err = logout(ctx, c.s, t, &b, &b)
	c.sources.Forget(t.name)
	return b.String(), err
}

// lineWriter hands each complete line to out, so the chat can print them as they arrive.
type lineWriter struct {
	out     func(string)
	partial []byte
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.partial = append(w.partial, p...)
	for {
		i := bytes.IndexByte(w.partial, '\n')
		if i < 0 {
			return len(p), nil
		}
		w.out(string(w.partial[:i]))
		w.partial = w.partial[i+1:]
	}
}

func (w *lineWriter) flush() {
	if len(w.partial) > 0 {
		w.out(string(w.partial))
		w.partial = nil
	}
}
