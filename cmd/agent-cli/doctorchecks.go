package main

import (
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/semiherdogan/agent-cli/internal/config"
)

// Only variable names are ever put into a report, never their values.
func checkProviders(r *report, cfg *config.Config, look lookups) {
	for _, name := range slices.Sorted(maps.Keys(cfg.Providers)) {
		p := cfg.Providers[name]
		item := "provider " + name
		if p.Type == config.ProviderClaudeCode {
			checkClaude(r, item, p, look)
			continue
		}
		if p.APIKeyEnv == "" {
			r.add(statusOK, item, "no key configured (needed for requests to this provider)")
		} else {
			checkVar(r, item, p.APIKeyEnv, "api_key_env")
		}
		for _, v := range headerVars(p) {
			checkVar(r, item, v, "header variable")
		}
	}
}

func checkVar(r *report, item, name, role string) {
	if envSet(name) {
		r.add(statusOK, item, "%s %s is set (needed for requests to this provider)", role, name)
		return
	}
	r.add(statusMissing, item, "%s %s is not set (needed for requests to this provider)", role, name)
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

func checkClaude(r *report, item string, p config.Provider, look lookups) {
	bin, err := look.claude(p.Command)
	if err == nil {
		// findBinary does not stat a command given as a path.
		_, err = os.Stat(bin)
	}
	if err != nil {
		r.add(statusMissing, item, "command %s not found (needed for models of this provider)", p.Command)
		return
	}
	r.add(statusOK, item, "command %s (needed for models of this provider)", bin)
}

func checkImageModel(r *report, cwd string, cfg *config.Config) {
	const item = "image_model"
	switch problem := imageTool(cwd, cfg).Problem; {
	case problem == imageModelUnset:
		r.add(statusOK, item, "not set; the image tool is off")
	case problem != "":
		r.add(statusProblem, item, "%s (needed for the image tool)", problem)
	default:
		m, _ := cfg.ResolveModel(cfg.ImageModel)
		r.add(statusOK, item, "%s (needed for the image tool)", m.Ref())
	}
}

func checkGuard(r *report, cfg *config.Config, look lookups) {
	const item = "agent-guard"
	path, err := look.path(cfg.Guard.Command)
	if err != nil {
		r.add(statusMissing, item, "command %s not found on PATH (needed for the bash tool, which fails closed without it)", cfg.Guard.Command)
		return
	}
	r.add(statusOK, item, "%s (needed for the bash tool)", path)
}

func checkCtags(r *report, hidden []string, look lookups) {
	const item = "universal-ctags"
	path, version, problem := look.ctags(hidden)
	if path == "" {
		r.add(statusMissing, item, "%s (needed for the outline tool)", problem)
		return
	}
	r.add(statusOK, item, "%s, %s (needed for the outline tool)", path, version)
}

func checkBrowser(r *report, look lookups) {
	const item = "browser"
	name, path, ok := look.browser()
	if !ok {
		r.add(statusMissing, item, "none found (optional; webfetch still works for plain pages)")
		return
	}
	r.add(statusOK, item, "%s at %s (optional; webfetch renders pages with it)", name, path)
}

func checkCatalog(r *report, e *env) {
	cat := e.snap.Catalog
	usable := 0
	for _, d := range cat.Agents {
		if d.Err == nil {
			usable++
		}
	}
	r.add(statusOK, "agents", "%d usable (needed for chat and run)", usable)
	r.add(statusOK, "skills", "%d found (optional)", len(cat.Skills))
	for _, w := range e.warnings {
		r.add(statusProblem, "loader", "%s", strings.Join(strings.Fields(w), " "))
	}
}
