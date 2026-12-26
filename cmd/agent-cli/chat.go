package main

import (
	"cmp"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/clipboard"
	"github.com/agentnative-labs/agent-cli/internal/session"
	"github.com/agentnative-labs/agent-cli/internal/tool"
	"github.com/agentnative-labs/agent-cli/internal/tui"
)

const (
	flagContinue      = "continue"
	flagContinueShort = "c"
	flagContinueHelp  = "resume the latest session in this directory"
	flagResume        = "resume"
	flagResumeHelp    = "resume the session with this id or unique id prefix"
	flagSessionID     = "session-id"
	flagSessionIDHelp = "start a new session with this UUID as its id"

	// terminator ends the flags; the initial prompt is accepted only after it, so a mistyped word costs no request.
	terminator          = "--"
	errPromptTerminator = "the prompt must follow " + terminator
	errExclusive        = "--" + flagContinue + " and --" + flagResume + " are mutually exclusive"
	errIDResume         = "--" + flagSessionID + " cannot be combined with --" + flagContinue + " or --" + flagResume
	errIDInUse          = "session id %s is in use; use --" + flagResume + " %s to continue it"

	headerJoiner  = " · "
	headerSession = "session "
)

type chatFlags struct {
	agent, model, profile, cwd, resume, id, prompt string
	cont, idGiven                                  bool
}

// validate checks the flag combination and normalises the session id. It returns a usage message.
func (f *chatFlags) validate() string {
	switch {
	case f.cont && f.resume != "":
		return errExclusive
	case f.idGiven && (f.cont || f.resume != ""):
		return errIDResume
	case f.idGiven:
		id, err := session.ParseID(f.id)
		if err != nil {
			return fmt.Sprintf("--%s: %v", flagSessionID, err)
		}
		f.id = id
	}
	return ""
}

func newChatFlagSet(f *chatFlags, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet(cmdChat, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&f.agent, flagAgent, "", flagAgentHelp)
	fs.StringVar(&f.model, flagModel, "", flagModelHelp)
	fs.StringVar(&f.profile, flagProfile, "", flagProfileHelp)
	fs.StringVar(&f.cwd, flagCwd, "", flagCwdHelp)
	fs.BoolVar(&f.cont, flagContinue, false, flagContinueHelp)
	fs.BoolVar(&f.cont, flagContinueShort, false, flagContinueHelp)
	fs.StringVar(&f.resume, flagResume, "", flagResumeHelp)
	fs.StringVar(&f.id, flagSessionID, "", flagSessionIDHelp)
	return fs
}

// parseChat reads the flags and the initial prompt; ok is false after a usage error was printed.
func parseChat(args []string, stderr io.Writer) (f chatFlags, ok bool) {
	fs := newChatFlagSet(&f, stderr)
	if err := fs.Parse(args); err != nil {
		return f, false
	}
	fs.Visit(func(fl *flag.Flag) { f.idGiven = f.idGiven || fl.Name == flagSessionID })
	rest := fs.Args()
	f.prompt = strings.TrimSpace(strings.Join(rest, " "))
	msg := f.validate()
	if before := len(args) - len(rest) - 1; msg == "" && len(rest) > 0 && (before < 0 || args[before] != terminator) {
		msg = errPromptTerminator
	}
	if msg != "" {
		_, _ = fmt.Fprintf(stderr, "agent-cli: %s\n\n%s", msg, usage)
		return f, false
	}
	return f, true
}

func chatCommand(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	f, ok := parseChat(args, stderr)
	if !ok {
		return exitUsage
	}
	if !isTerminal(stdin) || !isTerminal(stdout) {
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
	return newChatWith(f, stderr, realSignin())
}

func newChatWith(f chatFlags, stderr io.Writer, s signin) (agent.RunParams, tui.Options, error) {
	var opts tui.Options
	e, err := load(f.cwd, f.profile)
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
	if w := e.modelNotice(def, f.model); w != "" {
		warnings = append(warnings, w)
	}
	if f.idGiven {
		// The host relies on the file existing, so a failed write fails the start.
		if err := store.Create(sess); errors.Is(err, session.ErrExists) {
			return agent.RunParams{}, opts, fmt.Errorf(errIDInUse, sess.ID, sess.ID)
		} else if err != nil {
			return agent.RunParams{}, opts, err
		}
	}
	opts.Banner = true
	opts.Header = []string{
		cmdChat + " " + version,
		"@" + def.Name + headerJoiner + resolved.ProviderName + "/" + resolved.ID,
		e.cwd + headerJoiner + headerSession + session.ShortID(sess.ID),
	}
	for _, w := range warnings {
		opts.Header = append(opts.Header, warningPrefix+w)
	}
	opts.Header = append(opts.Header, notices...)
	opts.Prompt = f.prompt
	opts.Recorder = &session.Recorder{Store: store, Session: sess, Now: time.Now}
	opts.Clipboard, opts.ImageDir = clipboard.System(), tool.SpillDir()
	opts.Meter = tui.Meter{Usage: sess.Usage, Model: ref, Window: cfg.ContextWindow(ref), Profile: cfg.Active, Provider: resolved.ProviderName}
	params := e.params(def, f.model)
	params.Conversation = &agent.Conversation{Messages: agent.RepairHistory(sess.Messages), ClaudeCode: sess.ClaudeCode}
	withSignin(&params, &opts, s, e.loader)
	withModelHooks(&opts, e.loader)
	return params, opts, nil
}

// pickSession returns the session to resume, or a new one in cwd, and the warnings for
// session files it skipped.
func pickSession(store session.Store, f chatFlags, cwd string) (*session.Session, []string, error) {
	switch {
	case f.cont:
		return store.Latest(cwd)
	case f.resume != "":
		// Ids are stored lower-cased; a host may pass an upper-case UUID.
		sess, err := store.Resolve(strings.ToLower(f.resume))
		return sess, nil, err
	}
	sess := session.New(cwd, f.agent, time.Now())
	if f.idGiven {
		sess.ID = f.id
	}
	return sess, nil, nil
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
