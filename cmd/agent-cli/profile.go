package main

import (
	"fmt"
	"io"
	"os"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/config"
)

const (
	cmdProfile      = "profile"
	flagProfile     = "profile"
	flagProfileHelp = "model profile for this process only (default: " + config.EnvProfile + ", then the project's stored profile, then the stored profile, then config profile)"
	flagClear       = "clear"
	flagClearHelp   = "remove the stored profile"
	flagProject     = "project"
	flagProjectHelp = "store or clear the profile of the current project instead of the machine-wide one"
)

// profileCommand shows the profiles, or stores or clears this machine's or this project's active one.
func profileCommand(args []string, stdout, stderr io.Writer) int {
	fs, f := newProfileFlagSet(stderr)
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	name := fs.Arg(0)
	if fs.NArg() > 1 || (*f.clear && name != "") || (*f.project && !*f.clear && name == "") {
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
	l := &agent.Loader{ConfigPath: path, StateDir: stateDir}
	show := !*f.clear && name == ""
	if show || *f.project {
		if l.Cwd, err = os.Getwd(); err != nil {
			return fail(err)
		}
	}
	if show {
		return showProfiles(l, stdout, stderr)
	}
	var done string
	if *f.project {
		done, err = storeProjectProfile(l, name)
	} else {
		done, err = storeProfile(l, name)
	}
	if err != nil {
		return fail(err)
	}
	_, _ = fmt.Fprintln(stdout, done)
	if env := os.Getenv(config.EnvProfile); env != "" {
		_, _ = fmt.Fprintf(stdout, "note: %s=%s overrides the stored profile where it is set\n", config.EnvProfile, env)
	}
	if cwd, err := os.Getwd(); !*f.project && err == nil {
		l.Cwd = cwd
		projectNote(l, stdout)
	}
	return exitOK
}

func showProfiles(l *agent.Loader, stdout, stderr io.Writer) int {
	cfg, err := l.Config()
	if err != nil {
		return failer(stderr)(err)
	}
	for _, w := range cfg.Warnings {
		printWarning(stderr, w)
	}
	for _, line := range cfg.ProfileSummary() {
		_, _ = fmt.Fprintln(stdout, line)
	}
	if cfg.ActiveSource == config.SourceProject {
		_, _ = fmt.Fprintf(stdout, "project: %s\n", agent.ProjectRoot(l.Cwd))
	}
	if cfg.LocalPath != "" {
		_, _ = fmt.Fprintf(stdout, "local config: %s\n", cfg.LocalPath)
	}
	return exitOK
}

// storeProfile stores name machine-wide, or clears the stored choice when name is empty.
func storeProfile(l *agent.Loader, name string) (string, error) {
	if name == "" {
		return "stored profile cleared", config.ClearProfile(l.StateDir)
	}
	return "stored profile: " + name, config.SwitchProfile(l.ConfigPath, l.StateDir, name)
}

// storeProjectProfile stores name for the working directory's project, or clears it when name is empty.
func storeProjectProfile(l *agent.Loader, name string) (string, error) {
	root := agent.ProjectRoot(l.Cwd)
	if name == "" {
		return "project profile cleared for " + root, config.ClearProjectProfile(l.StateDir, root)
	}
	return fmt.Sprintf("stored profile for project %s: %s", root, name), config.SwitchProjectProfile(l.ConfigPath, l.StateDir, root, name)
}

// projectNote says when the project's own choice hides a machine-wide change here; a config
// that cannot be loaded only loses the note.
func projectNote(l *agent.Loader, stdout io.Writer) {
	cfg, err := l.Config()
	if err != nil || cfg.ActiveSource != config.SourceProject {
		return
	}
	_, _ = fmt.Fprintf(stdout, "note: this project uses profile %s from project state; it wins over the stored profile here (agent-cli %s --%s --%s removes it)\n", cfg.Active, cmdProfile, flagClear, flagProject)
}
