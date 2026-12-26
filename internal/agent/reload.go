package agent

import (
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/agentnative-labs/agent-cli/internal/config"
	"github.com/agentnative-labs/agent-cli/internal/tool"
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
	// StateDir holds the stored profile choice; empty ignores it.
	StateDir string
	// Profile is the --profile flag value; empty falls back to the environment, then the stored choice.
	Profile string
	// Home is the user's home directory; empty skips the user level.
	Home string
	// Cwd also locates the project whose stored profile wins over the global one; empty skips it.
	Cwd string
	// NewTools builds the tool registry for a config; nil keeps the run's registry.
	NewTools func(*config.Config) *tool.Registry

	mu   sync.Mutex
	last *Snapshot
	// shown holds the previous load's warnings, so a problem that persists is reported once.
	shown map[string]bool
	// lastShown is the text most recently let through Changed. A rate limit status can flip
	// back and forth, so only the latest text is remembered, not every one ever seen.
	lastShown string
}

// Changed reports whether text differs from the last one it let through, and records it.
// Every run and subagent of a chat shares one Loader, so each change is visible while
// every claude process repeating the current text stays silent.
func (l *Loader) Changed(text string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if text == l.lastShown {
		return false
	}
	l.lastShown = text
	return true
}

// Load returns a fresh snapshot and the warnings the previous load did not have. When
// the config cannot be loaded, the last good snapshot is returned with a warning; the
// error is returned only when there is none yet.
func (l *Loader) Load() (*Snapshot, []string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var warnings []string
	cfg, err := l.Config()
	switch {
	case err == nil:
		snap := &Snapshot{Config: cfg, Catalog: Load(cfg, l.Home, l.Cwd)}
		if l.NewTools != nil {
			snap.Tools = l.NewTools(cfg)
		}
		snap.Catalog.Warnings = append(slices.Clone(cfg.Warnings), snap.Catalog.Warnings...)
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

// Config reads the configuration with the active profile selected, as the next snapshot would.
func (l *Loader) Config() (*config.Config, error) {
	cfg, err := config.Load(l.ConfigPath)
	if err == nil {
		err = cfg.SelectProfile(l.Profile, l.StateDir, ProjectRoot(l.Cwd))
	}
	if err != nil {
		return nil, err
	}
	return cfg, nil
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
