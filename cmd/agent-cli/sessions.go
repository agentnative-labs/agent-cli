package main

import (
	"flag"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/semiherdogan/agent-cli/internal/session"
)

const (
	flagAll     = "all"
	flagAllHelp = "list sessions of every directory"

	updatedLayout  = "2006-01-02 15:04"
	columnPadding  = 2
	columnSep      = "\t"
	tabwriterWidth = 0
)

// sessionsCommand lists stored sessions, newest first.
func sessionsCommand(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet(cmdSessions, flag.ContinueOnError)
	fs.SetOutput(stderr)
	all := fs.Bool(flagAll, false, flagAllHelp)
	cwdFlag := fs.String(flagCwd, "", flagCwdHelp)
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	fail := failer(stderr)
	cwd, err := resolveCwd(*cwdFlag)
	if err != nil {
		return fail(err)
	}
	dir, err := session.DefaultDir()
	if err != nil {
		return fail(err)
	}
	filter := session.CanonicalDir(cwd)
	if *all {
		filter = ""
	}
	list, warnings, err := session.Store{Dir: dir}.List(filter)
	if err != nil {
		return fail(err)
	}
	for _, w := range warnings {
		printWarning(stderr, w)
	}
	tw := tabwriter.NewWriter(stdout, tabwriterWidth, tabwriterWidth, columnPadding, ' ', 0)
	for _, s := range list {
		cols := []string{s.ID, s.Updated.Local().Format(updatedLayout), s.Agent, fmt.Sprint(s.MessageCount)}
		if *all {
			cols = append(cols, s.Cwd)
		}
		_, _ = fmt.Fprintln(tw, strings.Join(append(cols, s.Title), columnSep))
	}
	if err := tw.Flush(); err != nil {
		return fail(err)
	}
	return exitOK
}
