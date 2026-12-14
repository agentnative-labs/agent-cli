package main

import (
	"cmp"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/semiherdogan/agent-cli/internal/agent"
	"github.com/semiherdogan/agent-cli/internal/clipboard"
	"github.com/semiherdogan/agent-cli/internal/session"
	"github.com/semiherdogan/agent-cli/internal/tool"
	"github.com/semiherdogan/agent-cli/internal/tui"
)

const (
	flagContinue      = "continue"
	flagContinueShort = "c"
	flagContinueHelp  = "resume the latest session in this directory"
	flagResume        = "resume"
	flagResumeHelp    = "resume the session with this id or unique id prefix"
)

type chatFlags struct {
	agent, model, cwd, resume string
	cont                      bool
}

func chatCommand(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet(cmdChat, flag.ContinueOnError)
	fs.SetOutput(stderr)
	var f chatFlags
	fs.StringVar(&f.agent, flagAgent, "", flagAgentHelp)
	fs.StringVar(&f.model, flagModel, "", flagModelHelp)
	fs.StringVar(&f.cwd, flagCwd, "", flagCwdHelp)
	fs.BoolVar(&f.cont, flagContinue, false, flagContinueHelp)
	fs.BoolVar(&f.cont, flagContinueShort, false, flagContinueHelp)
	fs.StringVar(&f.resume, flagResume, "", flagResumeHelp)
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() > 0 || (f.cont && f.resume != "") || !isTerminal(stdin) || !isTerminal(stdout) {
		_, _ = fmt.Fprint(stderr, usage)
		return exitUsage
	}
	fail := failer(stderr)
	params, opts, err := newChat(f, stderr)
	if err != nil {
		return fail(err)
	}
	err = tui.Run(params, opts, stdin, stdout)
	switch {
	case errors.Is(err, tea.ErrInterrupted):
		return exitInterrupted
	case err != nil:
		return fail(err)
	}
	return exitOK
}

// newChat prepares a new or resumed chat. A resumed session keeps its agent unless
// --agent is given and moves to the current directory. Without a session, skip warnings go to stderr.
func newChat(f chatFlags, stderr io.Writer) (agent.RunParams, tui.Options, error) {
	var opts tui.Options
	e, err := load(f.cwd)
	if err != nil {
		return agent.RunParams{}, opts, err
	}
	dir, err := session.DefaultDir()
	if err != nil {
		return agent.RunParams{}, opts, err
	}
	store, cwd := session.Store{Dir: dir}, session.CanonicalDir(e.cwd)
	sess, skipped, err := pickSession(store, f, cwd)
	if err != nil {
		for _, w := range skipped {
			printWarning(stderr, w)
		}
		return agent.RunParams{}, opts, err
	}
	warnings := append(slices.Clone(e.warnings), skipped...)
	var notices []string
	if sess.Cwd != cwd {
		notices = append(notices, fmt.Sprintf("session was started in %s; continuing in %s", sess.Cwd, cwd))
		sess.Cwd = cwd
	}
	def, err := primaryAgent(e.snap, cmp.Or(f.agent, sess.Agent))
	if err != nil {
		return agent.RunParams{}, opts, err
	}
	sess.Agent = def.Name
	cfg := e.snap.Config
	ref := cmp.Or(f.model, def.ModelRef(cfg))
	resolved, err := cfg.ResolveModel(ref)
	if err != nil {
		return agent.RunParams{}, opts, err
	}
	opts.Header = []string{fmt.Sprintf("%s  %s/%s  %s  session %s", def.Name, resolved.ProviderName, resolved.ID, e.cwd, session.ShortID(sess.ID))}
	for _, w := range warnings {
		opts.Header = append(opts.Header, warningPrefix+w)
	}
	opts.Header = append(opts.Header, notices...)
	opts.Recorder = &session.Recorder{Store: store, Session: sess, Now: time.Now}
	opts.Clipboard, opts.ImageDir = clipboard.System(), tool.SpillDir()
	opts.Meter = tui.Meter{Usage: sess.Usage, Model: ref, Window: cfg.ContextWindow(ref)}
	params := e.params(def, f.model)
	params.Conversation = &agent.Conversation{Messages: agent.RepairHistory(sess.Messages), ClaudeCode: sess.ClaudeCode}
	return params, opts, nil
}

// pickSession returns the session to resume, or a new one in cwd, and the warnings for
// session files it skipped.
func pickSession(store session.Store, f chatFlags, cwd string) (*session.Session, []string, error) {
	switch {
	case f.cont:
		return store.Latest(cwd)
	case f.resume != "":
		sess, err := store.Resolve(f.resume)
		return sess, nil, err
	}
	return session.New(cwd, f.agent, time.Now()), nil, nil
}

// isTerminal reports whether f is a character device, which is as close as the
// standard library gets to isatty.
func isTerminal(f any) bool {
	file, ok := f.(*os.File)
	if !ok || file == nil {
		return false
	}
	fi, err := file.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}
