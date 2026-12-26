package main

import (
	"cmp"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/config"
	"github.com/agentnative-labs/agent-cli/internal/modelcache"
)

const (
	maxSuggestions = 3
	// maxSuggestDistance is the edit distance up to which an id still counts as a typo of another.
	maxSuggestDistance = 3
	fetchedLayout      = "2006-01-02"
	unknownModelText   = "model %s/%s is not in the list of provider %s fetched on %s%s; run `agent-cli %s %s` to refresh it"
	didYouMean         = " (did you mean %s?)"
)

// modelNotice is the start-up warning about the model the primary agent will use, or "".
func (e *env) modelNotice(def agent.Definition, model string) string {
	return unknownModelWarning(e.snap.Config, e.loader.StateDir, cmp.Or(model, def.ModelRef(e.snap.Config)))
}

// printStartWarnings prints the load warnings and the model warning of a headless run to stderr.
func printStartWarnings(stderr io.Writer, e *env, agentName, model string) {
	for _, w := range e.warnings {
		printWarning(stderr, w)
	}
	if def, err := primaryAgent(e.snap, agentName); err == nil {
		if w := e.modelNotice(def, model); w != "" {
			printWarning(stderr, w)
		}
	}
}

// unknownModelWarning is a warning and never an error: the cache can be stale, and a model
// the provider added since must stay usable. It is empty without a usable cache entry.
func unknownModelWarning(cfg *config.Config, stateDir, ref string) string {
	m, err := cfg.ResolveModel(ref)
	if err != nil || stateDir == "" || m.Provider.Type == config.ProviderClaudeCode {
		return ""
	}
	entry, ok := modelcache.NewStore(stateDir).Load(cfg, m.ProviderName)
	if !ok {
		return ""
	}
	ids := make([]string, 0, len(entry.Models))
	for _, c := range entry.Models {
		if c.ID == m.ID {
			return ""
		}
		ids = append(ids, c.ID)
	}
	hint := ""
	if s := suggestIDs(m.ID, ids); len(s) > 0 {
		hint = fmt.Sprintf(didYouMean, plainCell(strings.Join(s, ", ")))
	}
	provider := plainCell(m.ProviderName)
	return fmt.Sprintf(unknownModelText, provider, plainCell(m.ID), provider, entry.Fetched.Local().Format(fetchedLayout), hint, cmdModels, provider)
}

// suggestIDs returns up to maxSuggestions ids: those that extend the typed id or that it
// extends first, then the closest by edit distance.
func suggestIDs(typed string, ids []string) []string {
	var related, near []string
	dist := map[string]int{}
	limit := min(maxSuggestDistance, len(typed)/2)
	lowTyped := strings.ToLower(typed)
	for _, id := range ids {
		low := strings.ToLower(id)
		if strings.HasPrefix(low, lowTyped) || strings.HasPrefix(lowTyped, low) {
			related = append(related, id)
		} else if abs(len(id)-len(typed)) <= limit {
			if d := editDistance(lowTyped, low); d <= limit {
				dist[id] = d
				near = append(near, id)
			}
		}
	}
	slices.SortFunc(related, func(a, b string) int {
		return cmp.Or(cmp.Compare(abs(len(a)-len(typed)), abs(len(b)-len(typed))), strings.Compare(a, b))
	})
	slices.SortFunc(near, func(a, b string) int { return cmp.Or(cmp.Compare(dist[a], dist[b]), strings.Compare(a, b)) })
	return append(related, near...)[:min(maxSuggestions, len(related)+len(near))]
}

func abs(n int) int { return max(n, -n) }

// editDistance is the Levenshtein distance over runes.
func editDistance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur := make([]int, len(rb)+1)
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			sub := prev[j-1]
			if ra[i-1] != rb[j-1] {
				sub++
			}
			cur[j] = min(sub, prev[j]+1, cur[j-1]+1)
		}
		prev = cur
	}
	return prev[len(rb)]
}
