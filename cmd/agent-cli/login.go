package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/semiherdogan/agent-cli/internal/config"
	"github.com/semiherdogan/agent-cli/internal/oauth"
	"github.com/semiherdogan/agent-cli/internal/subscription"
)

const (
	cmdLogin  = "login"
	cmdLogout = "logout"

	// loginTimeout is how long the browser sign-in may take.
	loginTimeout = 5 * time.Minute

	noneText = "none"
)

// signin is what login and logout reach outside the process; tests replace it so no
// keychain, browser or network is touched.
type signin struct {
	store    func(stateDir string) oauth.Store
	open     oauth.Opener
	http     *http.Client
	now      func() time.Time
	timeout  time.Duration
	describe func(providerType string) (subscription.Provider, bool)
}

func realSignin() signin {
	return signin{
		store:    func(stateDir string) oauth.Store { return oauth.NewStore(runtime.GOOS, stateDir) },
		open:     oauth.SystemOpener(runtime.GOOS),
		http:     &http.Client{},
		now:      time.Now,
		timeout:  loginTimeout,
		describe: subscription.Lookup,
	}
}

func (s signin) env(out io.Writer, stateDir string) subscription.Env {
	return subscription.Env{Out: out, Open: s.open, HTTP: s.http, Now: s.now, Timeout: s.timeout, LockDir: stateDir}
}

// sources is the process's token source cache over the same store and lock directory as login.
func (s signin) sources(stateDir string) *subscription.Sources {
	return &subscription.Sources{Store: s.store(stateDir), LockDir: stateDir, HTTP: s.http, Now: s.now, Describe: s.describe}
}

// target is the resolved provider of a login or logout.
type target struct {
	name     string
	desc     subscription.Provider
	store    oauth.Store
	stateDir string
}

// usageError marks a resolution failure that is a usage problem (exit 2).
type usageError struct{ msg string }

func (e usageError) Error() string { return e.msg }

// resolveTarget picks the provider named by arg, or the only one of a subscription type.
func resolveTarget(cfg *config.Config, arg string, describe func(string) (subscription.Provider, bool)) (string, subscription.Provider, error) {
	candidates := signinProviders(cfg, describe)
	if arg != "" {
		p, ok := cfg.Providers[arg]
		if !ok {
			return "", subscription.Provider{}, fmt.Errorf("unknown provider %q", arg)
		}
		desc, ok := describe(p.Type)
		if !ok {
			return "", subscription.Provider{}, fmt.Errorf("provider %s has type %s, which has no sign-in; sign-in providers: %s", arg, p.Type, listOrNone(candidates))
		}
		return arg, desc, nil
	}
	switch len(candidates) {
	case 0:
		return "", subscription.Provider{}, fmt.Errorf("no provider of type %s in the config; add one, for example providers: {chatgpt: {type: %s}}", config.ProviderChatGPT, config.ProviderChatGPT)
	case 1:
		desc, _ := describe(cfg.Providers[candidates[0]].Type)
		return candidates[0], desc, nil
	}
	return "", subscription.Provider{}, usageError{"several providers can sign in; name one: " + strings.Join(candidates, ", ")}
}

// signinProviders are the sorted names of the providers whose type has a sign-in.
func signinProviders(cfg *config.Config, describe func(string) (subscription.Provider, bool)) []string {
	var names []string
	for _, name := range slices.Sorted(maps.Keys(cfg.Providers)) {
		if _, ok := describe(cfg.Providers[name].Type); ok {
			names = append(names, name)
		}
	}
	return names
}

func listOrNone(names []string) string {
	if len(names) == 0 {
		return noneText
	}
	return strings.Join(names, ", ")
}

// loadTarget reads the config and resolves the provider argument.
func loadTarget(args []string, stderr io.Writer, s signin) (target, error) {
	if len(args) > 1 {
		return target{}, usageError{"at most one provider name"}
	}
	path, err := config.DefaultPath()
	if err != nil {
		return target{}, err
	}
	stateDir, err := config.StateDir()
	if err != nil {
		return target{}, err
	}
	cfg, err := config.Load(path)
	if err != nil {
		return target{}, err
	}
	for _, w := range cfg.Warnings {
		printWarning(stderr, w)
	}
	name, desc, err := resolveTarget(cfg, strings.Join(args, ""), s.describe)
	if err != nil {
		return target{}, err
	}
	return target{name: name, desc: desc, store: s.store(stateDir), stateDir: stateDir}, nil
}

// targetFailure prints err and returns the exit code for it.
func targetFailure(stderr io.Writer, err error) int {
	var u usageError
	if errors.As(err, &u) {
		_, _ = fmt.Fprintf(stderr, "agent-cli: %v\n\n%s", err, usage)
		return exitUsage
	}
	return failer(stderr)(err)
}

func signalContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
}

func loginCommand(args []string, stdout, stderr io.Writer) int {
	return loginWith(args, stdout, stderr, realSignin())
}

func loginWith(args []string, stdout, stderr io.Writer, s signin) int {
	fs := flag.NewFlagSet(cmdLogin, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { _, _ = fmt.Fprint(stderr, usage) }
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	t, err := loadTarget(fs.Args(), stderr, s)
	if err != nil {
		return targetFailure(stderr, err)
	}
	ctx, stop := signalContext()
	defer stop()
	return finishSignin(stderr, login(ctx, s, t, stdout, stderr))
}

func finishSignin(stderr io.Writer, err error) int {
	switch {
	case errors.Is(err, context.Canceled):
		_, _ = fmt.Fprintln(stderr, "agent-cli: interrupted")
		return exitInterrupted
	case err != nil:
		return failer(stderr)(err)
	}
	return exitOK
}

func login(ctx context.Context, s signin, t target, stdout, stderr io.Writer) error {
	acct, err := subscription.Login(ctx, t.desc, t.store, t.name, s.env(stdout, t.stateDir))
	if err != nil {
		return err
	}
	d := t.desc
	_, _ = fmt.Fprintf(stdout, "\nSigned in to %s as %s.\n%s\nManage usage: %s\n", d.Title, oauth.Clean(acct.Email), d.PlanNote, d.ManageURL)
	src := &subscription.Source{Provider: d, Store: t.store, Name: t.name, HTTP: s.http, Now: s.now, LockDir: t.stateDir}
	token, err := src.Token(ctx)
	var models []subscription.Model
	if err == nil {
		models, err = subscription.Models(ctx, d, s.http, token)
	}
	if err != nil {
		printWarning(stderr, "could not list the models: "+err.Error())
		return nil
	}
	_, _ = fmt.Fprintln(stdout, "Models (write them as shown in the config):")
	for _, m := range models {
		_, _ = fmt.Fprintf(stdout, "  %s/%s  %s\n", t.name, oauth.Clean(m.Slug), oauth.Clean(m.DisplayName))
	}
	return nil
}

func logoutCommand(args []string, stdout, stderr io.Writer) int {
	return logoutWith(args, stdout, stderr, realSignin())
}

func logoutWith(args []string, stdout, stderr io.Writer, s signin) int {
	fs := flag.NewFlagSet(cmdLogout, flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	t, err := loadTarget(fs.Args(), stderr, s)
	if err != nil {
		return targetFailure(stderr, err)
	}
	ctx, stop := signalContext()
	defer stop()
	return finishSignin(stderr, logout(ctx, s, t, stdout, stderr))
}

func logout(ctx context.Context, s signin, t target, stdout, stderr io.Writer) error {
	res, err := subscription.Logout(ctx, t.desc, t.store, t.name, s.env(stdout, t.stateDir))
	if err != nil {
		return err
	}
	if !res.WasSignedIn {
		_, _ = fmt.Fprintf(stdout, "%s: not signed in\n", t.name)
		return nil
	}
	if res.RevokeErr != nil {
		printWarning(stderr, "could not revoke the sign-in at "+t.desc.Title+": "+res.RevokeErr.Error())
	}
	_, _ = fmt.Fprintf(stdout, "%s: signed out\n", t.name)
	return nil
}
