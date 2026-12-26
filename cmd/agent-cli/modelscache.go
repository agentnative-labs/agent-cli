package main

import (
	"fmt"
	"io"

	"github.com/agentnative-labs/agent-cli/internal/config"
	"github.com/agentnative-labs/agent-cli/internal/modelcache"
	"github.com/agentnative-labs/agent-cli/internal/subscription"
)

// storeListing caches the complete list of a provider that was fetched; a failed fetch and a
// type without a list leave the previous file alone. A write failure is only a warning.
func storeListing(stderr io.Writer, cfg *config.Config, stateDir string, stateErr error, l listing, s signin) {
	// An empty answer is not stored: Load ignores it and it would wipe the previous good list.
	if l.err != nil || l.note != "" || stateErr != nil || len(l.models) == 0 {
		return
	}
	models := make([]modelcache.Model, 0, len(l.models))
	for _, m := range l.models {
		models = append(models, modelcache.Model{ID: m.id, Name: m.name, ContextWindow: m.window})
	}
	if err := modelcache.NewStore(stateDir).Save(l.name, cfg.Providers[l.name], models, s.now()); err != nil {
		printWarning(stderr, fmt.Sprintf("could not cache the %s model list: %v", plainCell(l.name), err))
	}
}

// storeSigninModels caches the list that a sign-in printed; the sign-in has succeeded
// already, so a write failure is not reported.
func storeSigninModels(t target, models []subscription.Model, s signin) {
	if len(models) == 0 {
		return
	}
	out := make([]modelcache.Model, 0, len(models))
	for _, m := range models {
		out = append(out, modelcache.Model{ID: m.Slug, Name: m.DisplayName, ContextWindow: m.ContextWindow})
	}
	_ = modelcache.NewStore(t.stateDir).Save(t.name, t.provider, out, s.now())
}
