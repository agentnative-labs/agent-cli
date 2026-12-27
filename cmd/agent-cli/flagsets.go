package main

import (
	"flag"
	"fmt"
	"io"
)

// The flag sets live in constructors so the completion table can be checked against them.

type runFlags struct {
	agent, model, cwd, profile *string
	json, bare                 *bool
}

func newRunFlagSet(stderr io.Writer) (*flag.FlagSet, runFlags) {
	fs := flag.NewFlagSet(cmdRun, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs, runFlags{
		agent:   fs.String(flagAgent, "", flagAgentHelp),
		model:   fs.String(flagModel, "", flagModelHelp),
		json:    fs.Bool(flagJSON, false, flagJSONHelp),
		bare:    fs.Bool(flagBare, false, flagBareHelp),
		cwd:     fs.String(flagCwd, "", flagCwdHelp),
		profile: fs.String(flagProfile, "", flagProfileHelp),
	}
}

// newCwdFlagSet is the flag set of the commands that take only --cwd.
func newCwdFlagSet(name string, stderr io.Writer) (*flag.FlagSet, *string) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs, fs.String(flagCwd, "", flagCwdHelp)
}

type agentsFlags struct {
	json *bool
	cwd  *string
}

func newAgentsFlagSet(stderr io.Writer) (*flag.FlagSet, agentsFlags) {
	fs := flag.NewFlagSet(cmdAgents, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs, agentsFlags{
		json: fs.Bool(flagJSON, false, flagJSONReportHelp),
		cwd:  fs.String(flagCwd, "", flagCwdHelp),
	}
}

type doctorFlags struct {
	json       *bool
	agent, cwd *string
}

func newDoctorFlagSet(stderr io.Writer) (*flag.FlagSet, doctorFlags) {
	fs := flag.NewFlagSet(cmdDoctor, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs, doctorFlags{
		json:  fs.Bool(flagJSON, false, flagJSONReportHelp),
		agent: fs.String(flagAgent, "", flagDoctorAgentHelp),
		cwd:   fs.String(flagCwd, "", flagCwdHelp),
	}
}

func newSessionsFlagSet(stderr io.Writer) (fs *flag.FlagSet, all *bool, cwd *string) {
	fs = flag.NewFlagSet(cmdSessions, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs, fs.Bool(flagAll, false, flagAllHelp), fs.String(flagCwd, "", flagCwdHelp)
}

type profileFlags struct {
	clear, project *bool
}

func newProfileFlagSet(stderr io.Writer) (*flag.FlagSet, profileFlags) {
	fs := flag.NewFlagSet(cmdProfile, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs, profileFlags{
		clear:   fs.Bool(flagClear, false, flagClearHelp),
		project: fs.Bool(flagProject, false, flagProjectHelp),
	}
}

// newUsageFlagSet is the flag set of the commands without flags; with printUsage a
// parse failure shows the usage text.
func newUsageFlagSet(name string, stderr io.Writer, printUsage bool) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	if printUsage {
		fs.Usage = func() { _, _ = fmt.Fprint(stderr, usage) }
	}
	return fs
}
