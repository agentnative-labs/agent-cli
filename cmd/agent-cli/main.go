// Command agent-cli is a minimal personal coding agent.
package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/config"
	"github.com/agentnative-labs/agent-cli/internal/guard"
	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/snapshot"
	"github.com/agentnative-labs/agent-cli/internal/tool"
	"github.com/agentnative-labs/agent-cli/internal/toollog"
)

const (
	exitOK          = 0
	exitError       = 1
	exitUsage       = 2
	exitInterrupted = 130

	cmdRun      = "run"
	cmdAgents   = "agents"
	cmdSessions = "sessions"
	cmdVersion  = "version"

	cmdChat = "agent-cli"

	flagPrefix    = "-"
	flagAgent     = "agent"
	flagAgentHelp = "primary agent (default: config default_agent, else default)"
	flagModel     = "model"
	flagModelHelp = "model alias or provider/model-id"
	flagCwd       = "cwd"
	flagCwdHelp   = "working directory (default: current directory)"
	flagJSON      = "json"
	flagJSONHelp  = "emit NDJSON events on stdout"
	// flagJSONReportHelp is for the commands that print one JSON value.
	flagJSONReportHelp = "print JSON on stdout"

	warningPrefix = "warning: "
)

var version = "dev"

const usage = `agent-cli: a minimal coding agent

Usage:
  agent-cli [--agent NAME] [--model REF] [--profile NAME] [--cwd DIR] [--continue | --resume ID | --session-id UUID] [-- "prompt"]
                                       interactive chat; needs a terminal; the prompt is sent as the next message, the first one in a new session
  agent-cli run [--agent NAME] [--model REF] [--profile NAME] [--json] [--cwd DIR] "prompt"   (prompt from stdin when omitted)
  agent-cli run --bare [--model REF] [--profile NAME] [--json] [--cwd DIR] "prompt"   one model call with only the prompt: no agent, instructions, skills or tools
  agent-cli agents [--json] [--cwd DIR]
  agent-cli profile [--project] [NAME | --clear]   show the profiles, or store the active one for this machine (--project: for this project)
  agent-cli sessions [--all] [--cwd DIR]
  agent-cli doctor [--cwd DIR] [--json [--agent NAME]]   report what the features need outside the binary (keys, programs, agents); --json exits 1 when a chat could not start
  agent-cli login [PROVIDER]    sign in to a subscription provider (type chatgpt) in the browser
  agent-cli logout [PROVIDER]   sign out of it and remove the stored tokens
  agent-cli models [PROVIDER] [FILTER]   list the models the providers offer now (FILTER: part of an id or name)
  agent-cli tool [--agent NAME] [--cwd DIR] [--profile NAME] [TOOL [--help | FLAGS... ARGS...]]   run a tool by hand, or list the tools with their usage counts
  agent-cli completion zsh|bash   print a shell completion script (load it with source <(agent-cli completion zsh))
  agent-cli version
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 || strings.HasPrefix(args[0], flagPrefix) {
		return chatCommand(args, stdin, stdout, stderr)
	}
	switch args[0] {
	case cmdRun:
		return runCommand(args[1:], stdin, stdout, stderr, realSignin())
	case cmdAgents:
		return agentsCommand(args[1:], stdout, stderr)
	case cmdSessions:
		return sessionsCommand(args[1:], stdout, stderr)
	case cmdProfile:
		return profileCommand(args[1:], stdout, stderr)
	case cmdDoctor:
		return doctorCommand(args[1:], stdout, stderr)
	case cmdLogin:
		return loginCommand(args[1:], stdout, stderr)
	case cmdLogout:
		return logoutCommand(args[1:], stdout, stderr)
	case cmdModels:
		return modelsCommand(args[1:], stdout, stderr)
	case cmdTool:
		return toolCommand(args[1:], stdout, stderr)
	case cmdCompletion:
		return completionCommand(args[1:], stdout, stderr)
	case cmdComplete:
		return completeCommand(args[1:], stdout)
	case cmdVersion:
		_, _ = fmt.Fprintln(stdout, version)
		return exitOK
	default:
		_, _ = fmt.Fprintf(stderr, "unknown command %q\n\n%s", args[0], usage)
		return exitUsage
	}
}

func runCommand(args []string, stdin io.Reader, stdout, stderr io.Writer, s signin) int {
	fs, f := newRunFlagSet(stderr)
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if *f.bare && *f.agent != "" {
		_, _ = fmt.Fprintf(stderr, "agent-cli: %s\n\n%s", errBareAgent, usage)
		return exitUsage
	}
	fail := failer(stderr)

	prompt := strings.Join(fs.Args(), " ")
	if prompt == "" {
		data, err := io.ReadAll(stdin)
		if err != nil {
			return fail(err)
		}
		prompt = strings.TrimSpace(string(data))
	}
	if prompt == "" {
		_, _ = fmt.Fprint(stderr, "agent-cli: empty prompt\n\n"+usage)
		return exitUsage
	}

	params, err := f.params(stderr)
	if err != nil {
		return fail(err)
	}

	// A closed terminal sends SIGHUP; it must stop the run so its process groups are killed.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	params.Conversation, params.Prompt, params.Sink = &agent.Conversation{}, prompt, newSink(*f.json, stdout, stderr)
	if sources, _, err := s.subscriptions(); err == nil {
		params.Subscriptions = sources
	}
	_, err = agent.Run(ctx, params)
	switch {
	case errors.Is(err, context.Canceled):
		_, _ = fmt.Fprintln(stderr, "agent-cli: interrupted")
		return exitInterrupted
	case err != nil:
		return fail(err)
	}
	return exitOK
}

func primaryAgent(snap *agent.Snapshot, name string) (agent.Definition, error) {
	return snap.Catalog.Lookup(cmp.Or(name, snap.Config.DefaultAgent, agent.DefaultName))
}

// newRegistry builds a snapshot's tools; changes is shared by every registry of the
// process, because it keeps what each run was shown.
func newRegistry(cwd string, cfg *config.Config, changes *tool.Changes) *tool.Registry {
	g := guard.Guard{Command: cfg.Guard.Command, Timeout: cfg.Guard.Timeout}
	secrets := cfg.SecretEnv()
	return tool.NewRegistry(
		tool.Read{Cwd: cwd},
		tool.Write{Cwd: cwd},
		tool.Edit{Cwd: cwd},
		tool.Bash{Cwd: cwd, Guard: g, Timeout: cfg.Limits.BashTimeout, MaxTimeout: cfg.Limits.BashMaxTimeout, HiddenEnv: secrets},
		&tool.Outline{Cwd: cwd, HiddenEnv: secrets},
		imageTool(cwd, cfg),
		tool.WebFetch{HiddenEnv: secrets},
		changes,
	)
}

// newChanges is the changes tool over the project of cwd; an empty stateDir leaves it unusable.
func newChanges(cwd, stateDir string) *tool.Changes {
	return &tool.Changes{Store: &snapshot.Store{StateDir: stateDir}, Root: agent.ProjectRoot(cwd)}
}

func agentsCommand(args []string, stdout, stderr io.Writer) int {
	fs, f := newAgentsFlagSet(stderr)
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	e, err := load(*f.cwd, "")
	if err != nil {
		return failer(stderr)(err)
	}
	if *f.json {
		for _, w := range e.warnings {
			printWarning(stderr, w)
		}
		if err := writeJSON(stdout, agentsJSON(e.snap)); err != nil {
			return failer(stderr)(err)
		}
		return exitOK
	}
	cfg, cat := e.snap.Config, e.snap.Catalog
	_, _ = fmt.Fprintln(stdout, cfg.ActiveLine())
	_, _ = fmt.Fprintln(stdout, "Agents:")
	for _, name := range slices.Sorted(maps.Keys(cat.Agents)) {
		d := cat.Agents[name]
		model := d.ModelRef(cfg)
		if m, err := cfg.ResolveModel(model); err == nil && m.Ref() != model {
			model += " (" + m.Ref() + ")"
		}
		if d.Err != nil {
			model = "error: " + d.Err.Error()
		}
		tools := slices.Clone(d.Tools)
		if len(d.Callable) > 0 {
			tools = append(tools, tool.AgentName)
		}
		_, _ = fmt.Fprintf(stdout, "  %s (%s)\n    model: %s\n    tools: %s\n    subagents: %s\n",
			name, d.Source, model, strings.Join(tools, ", "), strings.Join(d.Callable, ", "))
		if d.CatalogOff {
			_, _ = fmt.Fprintln(stdout, "    catalog: off")
		}
		if d.InstructionsOff {
			_, _ = fmt.Fprintln(stdout, "    instructions: off")
		}
	}
	_, _ = fmt.Fprintln(stdout, "Skills:")
	for _, s := range cat.Skills {
		_, _ = fmt.Fprintf(stdout, "  %s (%s)\n", s.Name, s.Source)
	}
	_, _ = fmt.Fprintln(stdout, "Warnings:")
	for _, w := range e.warnings {
		_, _ = fmt.Fprintf(stdout, "  %s\n", w)
	}
	return exitOK
}

func failer(stderr io.Writer) func(error) int {
	return func(err error) int {
		_, _ = fmt.Fprintf(stderr, "agent-cli: %v\n", err)
		return exitError
	}
}

// env is the working directory with the loader that every agent run reloads from,
// and the first snapshot with its warnings.
type env struct {
	cwd      string
	loader   *agent.Loader
	snap     *agent.Snapshot
	warnings []string
}

// newLoader resolves the working directory; profile is the --profile flag. Without a home
// directory only the project level is loaded and no stored profile is read.
func newLoader(cwdFlag, profile string) (*agent.Loader, error) {
	cwd, err := resolveCwd(cwdFlag)
	if err != nil {
		return nil, err
	}
	path, err := config.DefaultPath()
	if err != nil {
		return nil, err
	}
	home, _ := os.UserHomeDir()
	stateDir, _ := config.StateDir()
	return &agent.Loader{ConfigPath: path, StateDir: stateDir, Profile: profile, Home: home, Cwd: cwd}, nil
}

// load takes the first snapshot.
func load(cwdFlag, profile string) (*env, error) {
	l, err := newLoader(cwdFlag, profile)
	if err != nil {
		return nil, err
	}
	e := &env{cwd: l.Cwd, loader: l}
	changes := newChanges(l.Cwd, l.StateDir)
	l.NewTools = func(cfg *config.Config) *tool.Registry { return newRegistry(l.Cwd, cfg, changes) }
	e.snap, e.warnings, err = e.loader.Load()
	if err != nil {
		return nil, err
	}
	return e, nil
}

// params is the run template for the primary agent; model is the --model flag.
func (e *env) params(def agent.Definition, model string) agent.RunParams {
	return agent.RunParams{
		Definition: def,
		Tools:      e.snap.Tools,
		Config:     e.snap.Config,
		Client:     llm.NewClient(),
		Cwd:        e.cwd,
		Model:      model,
		Catalog:    e.snap.Catalog,
		Loader:     e.loader,
		ToolLog:    toollog.New(e.loader.StateDir),
	}
}

func printWarning(w io.Writer, text string) {
	_, _ = fmt.Fprintf(w, "agent-cli: %s%s\n", warningPrefix, text)
}

func resolveCwd(dir string) (string, error) {
	if dir == "" {
		return os.Getwd()
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	fi, err := os.Stat(abs)
	if err != nil {
		return "", err
	}
	if !fi.IsDir() {
		return "", fmt.Errorf("--cwd %s is not a directory", dir)
	}
	return abs, nil
}

// newSink serialises writes because tools emit events from several goroutines.
func newSink(jsonOut bool, stdout, stderr io.Writer) agent.Sink {
	var mu sync.Mutex
	if jsonOut {
		enc := json.NewEncoder(stdout)
		return func(ev agent.Event) {
			mu.Lock()
			defer mu.Unlock()
			_ = enc.Encode(ev)
		}
	}
	endsWithNewline := true
	return func(ev agent.Event) {
		mu.Lock()
		defer mu.Unlock()
		// Only the primary agent's text goes to stdout; subagent answers reach it as tool results.
		primary := ev.ParentRunID == ""
		switch ev.Kind {
		case agent.EventTextDelta:
			if primary {
				_, _ = io.WriteString(stdout, ev.Text)
				endsWithNewline = strings.HasSuffix(ev.Text, "\n")
			}
		case agent.EventToolFinished:
			status, who := "", ""
			if ev.IsError {
				status = " (error)"
			}
			if !primary {
				who = ev.Agent + " "
			}
			_, _ = fmt.Fprintf(stderr, "%s[%s] %s %dms%s\n", who, ev.Tool, ev.Summary, *ev.DurationMS, status)
		case agent.EventRunFinished:
			if primary && !endsWithNewline {
				_, _ = io.WriteString(stdout, "\n")
			}
		case agent.EventWarning:
			printWarning(stderr, ev.Text)
		}
	}
}
