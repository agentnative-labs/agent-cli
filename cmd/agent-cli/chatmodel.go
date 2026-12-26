package main

import (
	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/tui"
)

// withModelHooks gives the chat's /model command the start-up warning and the completion
// lists. Both read the config afresh, so a live reload applies.
func withModelHooks(opts *tui.Options, loader *agent.Loader) {
	opts.ModelWarning = func(ref string) string {
		cfg, err := loader.Config()
		if err != nil {
			return ""
		}
		return unknownModelWarning(cfg, loader.StateDir, ref)
	}
	opts.ModelCandidates = func() []tui.ModelCandidate {
		cfg, err := loader.Config()
		if err != nil {
			return nil
		}
		var out []tui.ModelCandidate
		for _, c := range shellCandidates(configCandidates(kindModel, cfg)) {
			out = append(out, tui.ModelCandidate{Value: c.name, Desc: c.desc})
		}
		return out
	}
}
