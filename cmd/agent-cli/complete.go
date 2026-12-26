package main

import (
	"cmp"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/config"
	"github.com/agentnative-labs/agent-cli/internal/session"
	"github.com/agentnative-labs/agent-cli/internal/subscription"
)

const (
	maxCompleteSessions = 50
	maxCandidateDesc    = 60
	candidateSep        = "\t"
	activeNote          = "active"
	providerNote        = "provider"
)

// candidate is one completion; the description is optional.
type candidate struct{ name, desc string }

// completeCommand prints the candidates of one kind, one per line, for the shell scripts. It
// runs on every Tab, so any failure prints nothing and the exit status stays 0. It reads only
// local files: no network, no keychain, no guard.
func completeCommand(args []string, stdout io.Writer) int {
	var out strings.Builder
	for _, c := range shellCandidates(completeCandidates(args)) {
		out.WriteString(c.name)
		if c.desc != "" {
			out.WriteString(candidateSep + c.desc)
		}
		out.WriteString("\n")
	}
	_, _ = io.WriteString(stdout, out.String())
	return exitOK
}

// shellCandidates cleans the candidates as the shell scripts receive them and drops the empty
// ones; the chat's /model menu uses it too, so both lists are the same.
func shellCandidates(in []candidate) []candidate {
	out := make([]candidate, 0, len(in))
	for _, c := range in {
		name := cleanCandidate(c.name, "")
		if name == "" {
			continue
		}
		out = append(out, candidate{name, truncateRunes(cleanCandidate(c.desc, " "), maxCandidateDesc)})
	}
	return out
}

// cleanCandidate drops control characters and whitespace, joining the pieces with sep.
func cleanCandidate(s, sep string) string {
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }), sep)
}

func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

func completeCandidates(args []string) []candidate {
	if len(args) == 0 {
		return nil
	}
	fs, cwdFlag := newCwdFlagSet(cmdComplete, io.Discard)
	profileFlag := fs.String(flagProfile, "", "")
	if fs.Parse(args[1:]) != nil {
		return nil
	}
	switch valueKind(args[0]) {
	case kindAgent:
		return agentCandidates(*cwdFlag, *profileFlag)
	case kindSession:
		return sessionCandidates(*cwdFlag)
	case kindTool:
		return toolCandidates(*cwdFlag, *profileFlag)
	case kindModel, kindProfile, kindProvider, kindSignin:
		// An unusable --cwd only loses the project's stored profile.
		cwd, _ := resolveCwd(*cwdFlag)
		cfg, err := completeConfig(cwd, *profileFlag)
		if err != nil {
			return nil
		}
		return configCandidates(valueKind(args[0]), cfg)
	}
	return nil
}

// completeConfig applies the profile typed on the line; an unknown one falls back to the
// default selection, because the user may still be typing it. cwd selects the project's
// stored profile.
func completeConfig(cwd, profile string) (*config.Config, error) {
	path, err := config.DefaultPath()
	if err != nil {
		return nil, err
	}
	stateDir, _ := config.StateDir()
	l := agent.Loader{ConfigPath: path, StateDir: stateDir, Profile: profile, Cwd: cwd}
	cfg, err := l.Config()
	if err != nil && profile != "" {
		l.Profile = ""
		return l.Config()
	}
	return cfg, err
}

func configCandidates(kind valueKind, cfg *config.Config) []candidate {
	var out []candidate
	switch kind {
	case kindModel:
		for _, alias := range cfg.Aliases() {
			target, ok := cfg.Profiles[cfg.Active][alias]
			if !ok {
				target = cfg.Models[alias]
			}
			out = append(out, candidate{alias, target})
		}
		out = append(out, providerCandidates(cfg)...)
	case kindProfile:
		for _, name := range cfg.ProfileNames() {
			c := candidate{name: name}
			if name == cfg.Active {
				c.desc = activeNote
			}
			out = append(out, c)
		}
	case kindProvider:
		for _, name := range slices.Sorted(maps.Keys(cfg.Providers)) {
			out = append(out, candidate{name, cmp.Or(cfg.Providers[name].Type, config.ProviderOpenAI)})
		}
	case kindSignin:
		for _, name := range signinProviders(cfg, subscription.Lookup) {
			desc, _ := subscription.Lookup(cfg.Providers[name].Type)
			out = append(out, candidate{name, desc.Title})
		}
	}
	return out
}

// agentCandidates lists the agents the loader would offer as primary, as `agent-cli agents` loads them.
func agentCandidates(cwdFlag, profile string) []candidate {
	cwd, err := resolveCwd(cwdFlag)
	if err != nil {
		return nil
	}
	cfg, err := completeConfig(cwd, profile)
	if err != nil {
		return nil
	}
	home, _ := os.UserHomeDir()
	cat := agent.Load(cfg, home, cwd)
	var out []candidate
	for _, name := range cat.Usable() {
		out = append(out, candidate{name, cat.Agents[name].Description})
	}
	return out
}

// toolCandidates lists the tools `agent-cli tool` can run, from the registry a load would build.
func toolCandidates(cwdFlag, profile string) []candidate {
	cwd, err := resolveCwd(cwdFlag)
	if err != nil {
		return nil
	}
	cfg, err := completeConfig(cwd, profile)
	if err != nil {
		return nil
	}
	reg := newRegistry(cwd, cfg, newChanges(cwd, ""))
	var out []candidate
	for _, name := range reg.Names() {
		t, _ := reg.Get(name)
		desc, _, _ := strings.Cut(t.Description(), "\n")
		out = append(out, candidate{name, desc})
	}
	return out
}

// sessionCandidates lists the stored sessions of the directory, newest first.
func sessionCandidates(cwdFlag string) []candidate {
	cwd, err := resolveCwd(cwdFlag)
	if err != nil {
		return nil
	}
	dir, err := session.DefaultDir()
	if err != nil {
		return nil
	}
	list, _, err := session.Store{Dir: dir}.List(session.CanonicalDir(cwd))
	if err != nil {
		return nil
	}
	var out []candidate
	for _, s := range list[:min(len(list), maxCompleteSessions)] {
		out = append(out, candidate{s.ID, fmt.Sprintf("%s %s", s.Updated.Local().Format(updatedLayout), s.Title)})
	}
	return out
}
