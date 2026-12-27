package main

import (
	"errors"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/agentnative-labs/agent-cli/internal/claudecode"
	"github.com/agentnative-labs/agent-cli/internal/config"
	"github.com/agentnative-labs/agent-cli/internal/guard"
	"github.com/agentnative-labs/agent-cli/internal/oauth"
	"github.com/agentnative-labs/agent-cli/internal/subscription"
)

// expiryLayout shows a token expiry in local time to the minute.
const expiryLayout = "2006-01-02 15:04 MST"

// Only variable names are ever put into a report, never their values.
func checkProviders(r *report, cfg *config.Config, look lookups) {
	for _, name := range slices.Sorted(maps.Keys(cfg.Providers)) {
		p := cfg.Providers[name]
		s := subject{kind: rowProvider, name: name, item: "provider " + name}
		if p.Type == config.ProviderClaudeCode {
			checkClaude(r, s, p, look)
			continue
		}
		if _, ok := subscription.Lookup(p.Type); ok {
			checkSignin(r, s, look)
			continue
		}
		if p.APIKeyEnv == "" {
			r.add(statusOK, s, "no key configured (needed for requests to this provider)")
		} else {
			checkVar(r, s, p.APIKeyEnv, "api_key_env")
		}
		for _, v := range headerVars(p) {
			checkVar(r, s, v, "header variable")
		}
	}
}

// checkSignin reports the stored sign-in without its tokens; not being signed in is a
// missing item like an unset key, only an unreadable store is a problem.
func checkSignin(r *report, s subject, look lookups) {
	stateDir, err := config.StateDir()
	var acct subscription.Account
	if err == nil {
		acct, err = look.account(stateDir, s.name)
	}
	switch {
	case err != nil:
		r.add(statusProblem, s, "sign-in unreadable: %s (needed for requests to this provider)", oneLine(err))
	case !acct.SignedIn:
		r.add(statusMissing, s, "not signed in (run agent-cli login %s)", s.name)
	case acct.Expiry.IsZero():
		r.add(statusOK, s, "signed in as %s, token expiry unknown", oauth.Clean(acct.Email))
	default:
		r.add(statusOK, s, "signed in as %s, token valid until %s", oauth.Clean(acct.Email), acct.Expiry.Local().Format(expiryLayout))
	}
}

func checkVar(r *report, s subject, name, role string) {
	if envSet(name) {
		r.add(statusOK, s, "%s %s is set (needed for requests to this provider)", role, name)
		return
	}
	r.add(statusMissing, s, "%s %s is not set (needed for requests to this provider)", role, name)
}

// headerVars lists the variables the headers reference, sorted and without duplicates.
func headerVars(p config.Provider) []string {
	seen := map[string]bool{}
	for _, v := range p.Headers {
		os.Expand(v, func(name string) string {
			seen[name] = true
			return ""
		})
	}
	return slices.Sorted(maps.Keys(seen))
}

// checkClaude proves only that the command exists: asking Claude Code about its login would start it.
func checkClaude(r *report, s subject, p config.Provider, look lookups) {
	bin, err := look.claude(p.Command)
	if err == nil {
		err = claudecode.CheckExecutable(bin)
	}
	switch {
	case errors.Is(err, claudecode.ErrNotExecutable):
		r.add(statusProblem, s, "command %s is %v (needed for models of this provider)", bin, err)
	case err != nil:
		r.add(statusMissing, s, "command %s not found (needed for models of this provider)", p.Command)
	default:
		r.add(statusOK, s, "command %s; whether Claude Code is logged in is not checked (needed for models of this provider)", bin)
	}
}

func checkImageModel(r *report, cwd string, cfg *config.Config) {
	s := subject{kind: rowImageModel, item: "image_model"}
	switch problem := imageTool(cwd, cfg).Problem; {
	case problem == imageModelUnset:
		r.add(statusOK, s, "not set; the image tool is off")
	case problem != "":
		r.add(statusProblem, s, "%s (needed for the image tool)", problem)
	default:
		m, _ := cfg.ResolveModel(cfg.ImageModel)
		r.add(statusOK, s, "%s (needed for the image tool)", m.Ref())
	}
}

func checkGuard(r *report, cfg *config.Config, look lookups) {
	s := subject{kind: rowGuard, item: "agent-guard"}
	path, err := look.path(cfg.Guard.Command)
	if err != nil {
		r.add(statusMissing, s, "command %s not found on PATH (needed for the bash tool, which fails closed without it); install: %s", cfg.Guard.Command, guard.InstallURL)
		return
	}
	r.add(statusOK, s, "%s (needed for the bash tool)", path)
}

func checkCtags(r *report, hidden []string, look lookups) {
	s := subject{kind: rowCtags, item: "universal-ctags"}
	path, version, problem := look.ctags(hidden)
	if path == "" {
		r.add(statusMissing, s, "%s (needed for the outline tool)", problem)
		return
	}
	r.add(statusOK, s, "%s, %s (needed for the outline tool)", path, version)
}

func checkBrowser(r *report, look lookups) {
	s := subject{kind: rowBrowser, item: "browser"}
	name, path, ok := look.browser()
	if !ok {
		r.add(statusMissing, s, "none found (optional; webfetch still works for plain pages)")
		return
	}
	r.add(statusOK, s, "%s at %s (optional; webfetch renders pages with it)", name, path)
}

func checkGit(r *report, look lookups) {
	s := subject{kind: rowGit, item: "git"}
	path, version, err := look.git()
	if err != nil {
		r.add(statusMissing, s, "%s (needed for review tracking and the changes tool)", oneLine(err))
		return
	}
	r.add(statusOK, s, "%s, %s (needed for review tracking and the changes tool)", path, version)
}

func checkCatalog(r *report, e *env) {
	cat := e.snap.Catalog
	usable := 0
	for _, d := range cat.Agents {
		if d.Err == nil {
			usable++
		}
	}
	r.add(statusOK, subject{kind: rowAgents, item: "agents"}, "%d usable (needed for chat and run)", usable)
	r.add(statusOK, subject{kind: rowSkills, item: "skills"}, "%d found (optional)", len(cat.Skills))
	for _, w := range e.warnings {
		r.add(statusProblem, subject{kind: rowLoader, item: "loader"}, "%s", strings.Join(strings.Fields(w), " "))
	}
}
