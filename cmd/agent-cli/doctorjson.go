package main

import (
	"cmp"

	"github.com/agentnative-labs/agent-cli/internal/agent"
)

// rowKind names what a doctor row is about. Hosts match on it, so a value never changes.
type rowKind string

const (
	rowVersion    rowKind = "version"
	rowConfig     rowKind = "config"
	rowProvider   rowKind = "provider"
	rowImageModel rowKind = "image_model"
	rowGuard      rowKind = "agent_guard"
	rowCtags      rowKind = "ctags"
	rowBrowser    rowKind = "browser"
	rowGit        rowKind = "git"
	rowAgents     rowKind = "agents"
	rowSkills     rowKind = "skills"
	rowLoader     rowKind = "loader"
)

// subject identifies a row: item is the display text, name the config name of a named thing.
type subject struct {
	kind       rowKind
	name, item string
}

type checkJSON struct {
	Kind   rowKind `json:"kind"`
	Name   string  `json:"name,omitempty"`
	Status string  `json:"status"`
	Item   string  `json:"item"`
	Detail string  `json:"detail"`
}

type doctorJSON struct {
	Ready    bool        `json:"ready"`
	Agent    string      `json:"agent"`
	ModelRef string      `json:"model_ref"`
	Checks   []checkJSON `json:"checks"`
}

func (r *report) json() []checkJSON {
	out := make([]checkJSON, len(r.checks))
	for i, c := range r.checks {
		out[i] = checkJSON{Kind: c.subject.kind, Name: c.subject.name, Status: c.status, Item: plainCell(c.subject.item), Detail: plainCell(c.detail)}
	}
	return out
}

// readiness answers whether a chat with the agent could start and send its first request.
// e is nil when the config did not load, which has its row. The error says why the agent or
// its model cannot be used, since no row is about the evaluated agent.
func (r *report) readiness(e *env, agentName string) (doctorJSON, error) {
	out := doctorJSON{Agent: agentName, Checks: r.json()}
	if e == nil {
		return out, nil
	}
	cfg := e.snap.Config
	out.Agent = cmp.Or(agentName, cfg.DefaultAgent, agent.DefaultName)
	def, err := primaryAgent(e.snap, agentName)
	if err != nil {
		return out, err
	}
	m, err := cfg.ResolveModel(def.ModelRef(cfg))
	if err != nil {
		return out, err
	}
	out.ModelRef = m.Ref()
	out.Ready = r.providerOK(m.ProviderName)
	return out, nil
}

// providerOK wants every row of the provider ok: one can have a key row and header rows.
func (r *report) providerOK(name string) bool {
	found := false
	for _, c := range r.checks {
		if c.subject.kind != rowProvider || c.subject.name != name {
			continue
		}
		if c.status != statusOK {
			return false
		}
		found = true
	}
	return found
}
