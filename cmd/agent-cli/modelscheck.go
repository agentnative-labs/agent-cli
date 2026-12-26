package main

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/agentnative-labs/agent-cli/internal/config"
)

// staleEntries compares what the config says about provider with its live list: entries the
// provider does not offer, and context windows that differ from the provider's own figure.
func staleEntries(cfg *config.Config, provider string, live []liveModel) (notOffered, mismatches []string) {
	offered := make(map[string]liveModel, len(live))
	for _, m := range live {
		offered[m.id] = m
	}
	// idOf resolves ref through models only, like the alias column; the command applies no profile.
	idOf := func(ref string) (string, bool) {
		if alias, ok := cfg.Models[ref]; ok {
			ref = alias
		}
		name, id, ok := strings.Cut(ref, refSeparator)
		return id, ok && name == provider && id != ""
	}
	check := func(label, ref string) {
		if id, ok := idOf(ref); ok && !has(offered, id) {
			notOffered = append(notOffered, fmt.Sprintf("%s = %s", label, ref))
		}
	}
	for _, alias := range slices.Sorted(maps.Keys(cfg.Models)) {
		check("models."+alias, cfg.Models[alias])
	}
	check("default_model", cfg.DefaultModel)
	if cfg.ImageModel != "" {
		check("image_model", cfg.ImageModel)
	}
	for _, key := range slices.Sorted(maps.Keys(cfg.Context)) {
		label := "context." + key
		id, ok := idOf(key)
		if !ok {
			continue
		}
		m, found := offered[id]
		switch {
		case !found:
			// An alias key is already reported through its models entry.
			if _, isAlias := cfg.Models[key]; !isAlias {
				notOffered = append(notOffered, label)
			}
		case m.window > 0 && m.window != cfg.Context[key]:
			mismatches = append(mismatches, fmt.Sprintf("%s: configured %d, provider says %d", label, cfg.Context[key], m.window))
		}
	}
	return notOffered, mismatches
}

func has(m map[string]liveModel, id string) bool {
	_, ok := m[id]
	return ok
}
