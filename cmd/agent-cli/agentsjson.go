package main

import (
	"encoding/json"
	"io"
	"maps"
	"slices"

	"github.com/agentnative-labs/agent-cli/internal/agent"
)

type agentJSON struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Model       string `json:"model"`
	ModelRef    string `json:"model_ref"`
	Source      string `json:"source"`
	Error       string `json:"error,omitempty"`
}

// agentsJSON lists the catalog sorted by name; it is never nil, so an empty one encodes as [].
func agentsJSON(snap *agent.Snapshot) []agentJSON {
	out := make([]agentJSON, 0, len(snap.Catalog.Agents))
	for _, name := range slices.Sorted(maps.Keys(snap.Catalog.Agents)) {
		d := snap.Catalog.Agents[name]
		a := agentJSON{Name: name, Description: d.Description, Model: d.Model, Source: d.Source}
		if m, err := snap.Config.ResolveModel(d.ModelRef(snap.Config)); err == nil {
			a.ModelRef = m.Ref()
		}
		if d.Err != nil {
			a.Error = d.Err.Error()
		}
		out = append(out, a)
	}
	return out
}

// writeJSON prints v as one line.
func writeJSON(w io.Writer, v any) error {
	return json.NewEncoder(w).Encode(v)
}
