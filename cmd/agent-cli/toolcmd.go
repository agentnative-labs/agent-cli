package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/guard"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

const (
	cmdTool = "tool"

	flagToolAgentHelp = "agent name the call runs as; it decides the guard policy of bash (default: config default_agent, else default)"
)

// toolEnv is what a direct tool run needs from the loaded configuration.
type toolEnv struct {
	reg      *tool.Registry
	stateDir string
	agent    string
}

// newToolFlagSet is the flag set in front of the tool name; the tool's own flags come after it.
func newToolFlagSet(stderr io.Writer) (fs *flag.FlagSet, agentName, cwd, profile *string) {
	fs = newUsageFlagSet(cmdTool, stderr, true)
	return fs, fs.String(flagAgent, "", flagToolAgentHelp), fs.String(flagCwd, "", flagCwdHelp), fs.String(flagProfile, "", flagProfileHelp)
}

func toolCommand(args []string, stdout, stderr io.Writer) int {
	fs, agentFlag, cwdFlag, profileFlag := newToolFlagSet(stderr)
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	e, err := load(*cwdFlag, *profileFlag)
	if err != nil {
		return failer(stderr)(err)
	}
	te := toolEnv{reg: e.snap.Tools, stateDir: e.loader.StateDir, agent: cmp.Or(*agentFlag, e.snap.Config.DefaultAgent, agent.DefaultName)}
	rest := fs.Args()
	if len(rest) == 0 {
		return listTools(te, stdout, stderr)
	}
	// A closed terminal sends SIGHUP; it must stop the call so a bash child is killed.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	return runTool(ctx, te, rest[0], rest[1:], stdout, stderr)
}

// runTool maps the command line onto the tool's schema and runs it through Registry.Run, the
// path an agent's call takes. The call is not written to the usage log: it is not agent usage.
func runTool(ctx context.Context, te toolEnv, name string, args []string, stdout, stderr io.Writer) int {
	t, ok := te.reg.Get(name)
	if !ok {
		_, _ = fmt.Fprintf(stderr, "agent-cli: unknown tool %q (available: %s)\n", name, strings.Join(te.reg.Names(), ", "))
		return exitUsage
	}
	if !guard.ValidAgentName(te.agent) {
		_, _ = fmt.Fprintf(stderr, "agent-cli: invalid agent name %q\n", te.agent)
		return exitUsage
	}
	schema := t.Schema()
	fs, values := newToolArgFlagSet(name, schema)
	switch err := fs.Parse(args); {
	case errors.Is(err, flag.ErrHelp):
		printToolHelp(stdout, t)
		return exitOK
	case err != nil:
		return toolUsageError(stderr, name, err)
	}
	if err := fillPositionals(schema, values, fs.Args()); err != nil {
		return toolUsageError(stderr, name, err)
	}
	raw, err := json.Marshal(values)
	if err != nil {
		return failer(stderr)(err)
	}
	res := te.reg.Run(ctx, name, tool.Call{Agent: te.agent, Args: raw})
	if ctx.Err() != nil {
		_, _ = fmt.Fprintln(stderr, "agent-cli: interrupted")
		return exitInterrupted
	}
	if res.IsError {
		_, _ = io.WriteString(stderr, withNewline(res.Text))
		return exitError
	}
	// Only the terminal copy gets a final newline (zsh shows `%` without one); the model's text is unchanged.
	text := res.Text
	if text != "" {
		text = withNewline(text)
	}
	_, _ = io.WriteString(stdout, text)
	if res.Image != nil {
		_, _ = io.WriteString(stdout, withNewline(fmt.Sprintf("[image: %s, %d bytes]", res.Image.MIME, len(res.Image.Data))))
	}
	return exitOK
}

func withNewline(s string) string {
	if strings.HasSuffix(s, "\n") {
		return s
	}
	return s + "\n"
}

func toolUsageError(stderr io.Writer, name string, err error) int {
	_, _ = fmt.Fprintf(stderr, "agent-cli: %v\nsee: agent-cli tool %s --help\n", err, name)
	return exitUsage
}

// newToolArgFlagSet registers one flag per schema property; values collects what was set,
// already converted to the property's JSON type.
func newToolArgFlagSet(name string, s tool.Schema) (*flag.FlagSet, map[string]any) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	values := map[string]any{}
	for key, p := range s.Properties {
		set := func(raw string) error {
			v, err := convertArg(key, p, raw)
			if err == nil {
				values[key] = v
			}
			return err
		}
		if p.Type == tool.TypeBoolean {
			fs.BoolFunc(key, p.Description, set)
		} else {
			fs.Func(key, p.Description, set)
		}
	}
	return fs, values
}

func convertArg(name string, p tool.Property, raw string) (any, error) {
	if len(p.Enum) > 0 && !slices.Contains(p.Enum, raw) {
		return nil, fmt.Errorf("%s must be one of %s", name, strings.Join(p.Enum, ", "))
	}
	switch p.Type {
	case tool.TypeInteger:
		n, err := strconv.Atoi(raw)
		if err != nil {
			return nil, fmt.Errorf("%s must be an integer, got %q", name, raw)
		}
		return n, nil
	case tool.TypeBoolean:
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return nil, fmt.Errorf("%s must be true or false, got %q", name, raw)
		}
		return b, nil
	}
	return raw, nil
}

// fillPositionals gives the positional arguments to the required properties in schema order,
// skipping those already set by a flag.
func fillPositionals(s tool.Schema, values map[string]any, pos []string) error {
	for _, key := range s.Required {
		if _, set := values[key]; set {
			continue
		}
		if len(pos) == 0 {
			return fmt.Errorf("missing required argument %s (%s)", strings.ToUpper(key), flagPrefix+flagPrefix+key)
		}
		v, err := convertArg(key, s.Properties[key], pos[0])
		if err != nil {
			return err
		}
		values[key], pos = v, pos[1:]
	}
	if len(pos) > 0 {
		return fmt.Errorf("unexpected argument %q", pos[0])
	}
	return nil
}
