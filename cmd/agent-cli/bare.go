package main

import (
	"cmp"
	"io"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/llm"
)

const (
	flagBare     = "bare"
	flagBareHelp = "send only the prompt: no agent, instructions, skills or tools"

	errBareAgent = "--" + flagBare + " uses no agent and cannot be combined with --" + flagAgent
)

// params builds the run for the flags and prints its start warnings to stderr.
func (f runFlags) params(stderr io.Writer) (agent.RunParams, error) {
	if *f.bare {
		return bareParams(*f.cwd, *f.profile, *f.model, stderr)
	}
	e, err := load(*f.cwd, *f.profile)
	if err != nil {
		return agent.RunParams{}, err
	}
	printStartWarnings(stderr, e, *f.agent, *f.model)
	def, err := primaryAgent(e.snap, *f.agent)
	if err != nil {
		return agent.RunParams{}, err
	}
	return e.params(def, *f.model), nil
}

// bareParams reads the config only: no agent file is loaded, so a broken one cannot fail the
// run, and without tools there is no guard check, review tracking or usage log.
func bareParams(cwdFlag, profile, model string, stderr io.Writer) (agent.RunParams, error) {
	l, err := newLoader(cwdFlag, profile)
	if err != nil {
		return agent.RunParams{}, err
	}
	cfg, err := l.Config()
	if err != nil {
		return agent.RunParams{}, err
	}
	for _, w := range cfg.Warnings {
		printWarning(stderr, w)
	}
	if w := unknownModelWarning(cfg, l.StateDir, cmp.Or(model, cfg.DefaultModel)); w != "" {
		printWarning(stderr, w)
	}
	return agent.RunParams{Bare: true, Config: cfg, Client: llm.NewClient(), Cwd: l.Cwd, Model: model}, nil
}
