package main

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode"

	"github.com/agentnative-labs/agent-cli/internal/config"
	"github.com/agentnative-labs/agent-cli/internal/modelcache"
)

const windowNote = "%d ctx"

// providerCandidates offers every model id of a provider whose list `agent-cli models` stored,
// and only the "provider/" prefix of the others. It reads the local cache; Tab never asks a provider.
func providerCandidates(cfg *config.Config) []candidate {
	dir, stateErr := config.StateDir()
	var out []candidate
	for _, name := range slices.Sorted(maps.Keys(cfg.Providers)) {
		var e modelcache.Entry
		ok := false
		// Without a state directory the store would point at a relative path.
		if stateErr == nil {
			e, ok = modelcache.NewStore(dir).Load(cfg, name)
		}
		if ok {
			for _, m := range e.Models {
				if !safeModelID(m.ID) {
					continue
				}
				out = append(out, candidate{name + refSeparator + m.ID, modelNote(m)})
			}
			continue
		}
		out = append(out, candidate{name + refSeparator, providerNote})
	}
	return out
}

// safeIDPunct are the non-alphanumeric characters an offered id may contain. Bash inserts a
// reply unescaped, so an id from a provider answer with shell syntax must never be offered.
const safeIDPunct = "._:/~@+-"

func safeModelID(id string) bool {
	for _, r := range id {
		alnum := r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r))
		if !alnum && !strings.ContainsRune(safeIDPunct, r) {
			return false
		}
	}
	return id != ""
}

// modelNote is the display name when it adds to the id, then the context window.
func modelNote(m modelcache.Model) string {
	var parts []string
	if m.Name != "" && m.Name != m.ID {
		parts = append(parts, m.Name)
	}
	if m.ContextWindow > 0 {
		parts = append(parts, fmt.Sprintf(windowNote, m.ContextWindow))
	}
	return strings.Join(parts, ", ")
}
