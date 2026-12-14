package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/semiherdogan/agent-cli/internal/agent"
	"github.com/semiherdogan/agent-cli/internal/config"
)

const (
	cmdProfile      = "profile"
	flagProfile     = "profile"
	flagProfileHelp = "model profile for this process only (default: " + config.EnvProfile + ", then the stored profile, then config profile)"
	flagClear       = "clear"
	flagClearHelp   = "remove the stored profile"
)

// profileCommand shows the profiles, or stores or clears this machine's active one.
func profileCommand(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet(cmdProfile, flag.ContinueOnError)
	fs.SetOutput(stderr)
	clear := fs.Bool(flagClear, false, flagClearHelp)
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() > 1 || (*clear && fs.NArg() > 0) {
		_, _ = fmt.Fprint(stderr, usage)
		return exitUsage
	}
	fail := failer(stderr)
	path, err := config.DefaultPath()
	if err != nil {
		return fail(err)
	}
	stateDir, err := config.StateDir()
	if err != nil {
		return fail(err)
	}
	var done string
	switch {
	case *clear:
		err, done = config.ClearProfile(stateDir), "stored profile cleared"
	case fs.NArg() == 1:
		err, done = config.SwitchProfile(path, stateDir, fs.Arg(0)), "stored profile: "+fs.Arg(0)
	default:
		l := agent.Loader{ConfigPath: path, StateDir: stateDir}
		cfg, err := l.Config()
		if err != nil {
			return fail(err)
		}
		for _, w := range cfg.Warnings {
			printWarning(stderr, w)
		}
		for _, line := range cfg.ProfileSummary() {
			_, _ = fmt.Fprintln(stdout, line)
		}
		if cfg.LocalPath != "" {
			_, _ = fmt.Fprintf(stdout, "local config: %s\n", cfg.LocalPath)
		}
		return exitOK
	}
	if err != nil {
		return fail(err)
	}
	_, _ = fmt.Fprintln(stdout, done)
	if env := os.Getenv(config.EnvProfile); env != "" {
		_, _ = fmt.Fprintf(stdout, "note: %s=%s overrides the stored profile where it is set\n", config.EnvProfile, env)
	}
	return exitOK
}
