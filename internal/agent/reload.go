package agent

import (
	"fmt"
	"strings"
	"sync"

	"github.com/semiherdogan/agent-cli/internal/config"
	"github.com/semiherdogan/agent-cli/internal/tool"
)

const reloadFailedWarning = "reload failed, still using the last good configuration: %v"

// Snapshot is the configuration one agent run uses from start to finish. Nothing
// modifies it after loading, so concurrent runs can share it.
type Snapshot struct {
	Config  *config.Config
	Catalog *Catalog
	// Tools is nil when the loader has no NewTools.
	Tools *tool.Registry
}

// Loader reads a fresh snapshot for every agent run, so edits to the config, agent
// files, AGENTS.md and skills apply from the next run without a file watcher.
type Loader struct {
	ConfigPath string
	// Home is the user's home directory; empty skips the user level.
	Home string
	Cwd  string
	// NewTools builds the tool registry for a config; nil keeps the run's registry.
	NewTools func(*config.Config) *tool.Registry

	mu   sync.Mutex
	last *Snapshot
	// shown holds the previous load's warnings, so a problem that persists is reported once.
	shown map[string]bool
}

// Load returns a fresh snapshot and the warnings the previous load did not have. When
// the config cannot be loaded, the last good snapshot is returned with a warning; the
// error is returned only when there is none yet.
func (l *Loader) Load() (*Snapshot, []string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var warnings []string
	cfg, err := config.Load(l.ConfigPath)
	switch {
	case err == nil:
		snap := &Snapshot{Config: cfg, Catalog: Load(cfg, l.Home, l.Cwd)}
		if l.NewTools != nil {
			snap.Tools = l.NewTools(cfg)
		}
		l.last = snap
		warnings = snap.Catalog.Warnings
	case l.last == nil:
		return nil, nil, err
	default:
		warnings = append(append(warnings, l.last.Catalog.Warnings...), fmt.Sprintf(reloadFailedWarning, err))
	}
	current := make(map[string]bool, len(warnings))
	var fresh []string
	for _, w := range warnings {
		if !l.shown[w] && !current[w] {
			fresh = append(fresh, w)
		}
		current[w] = true
	}
	l.shown = current
	return l.last, fresh, nil
}

// Lookup returns a usable definition or an error naming the usable ones.
func (c *Catalog) Lookup(name string) (Definition, error) {
	def, ok := c.Agents[name]
	switch {
	case !ok:
		return Definition{}, fmt.Errorf("agent %q not found; available: %s", name, strings.Join(c.Usable(), ", "))
	case def.Err != nil:
		return Definition{}, fmt.Errorf("agent %s: %w", name, def.Err)
	}
	return def, nil
}
