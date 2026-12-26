// Package modelcache keeps the model lists that `agent-cli models` fetched, one JSON file per
// provider under the state directory, for shell completion and the start-up model check.
// A file holds no credential: the base URL is stored without user info, query and fragment.
package modelcache

import (
	"cmp"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/config"
)

const (
	dirName     = "models"
	fileExt     = ".json"
	tempPattern = ".models-*.tmp"
	dirMode     = 0o700
	fileMode    = 0o600
)

// Model is one cached model; ContextWindow is in tokens and 0 when unknown.
type Model struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	ContextWindow int    `json:"context_window"`
}

// Entry is the stored list of one provider and what it was fetched from.
type Entry struct {
	Provider string    `json:"provider"`
	Type     string    `json:"type"`
	BaseURL  string    `json:"base_url"`
	Fetched  time.Time `json:"fetched"`
	Models   []Model   `json:"models"`
}

// Store is the directory of the cache files.
type Store struct{ Dir string }

// NewStore places the cache in the models subdirectory of the state directory.
func NewStore(stateDir string) Store { return Store{Dir: filepath.Join(stateDir, dirName)} }

// ValidName reports whether a provider name is safe to use as a file name.
func ValidName(name string) bool {
	for _, r := range name {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '.' && r != '_' && r != '-' {
			return false
		}
	}
	return name != ""
}

// identity is what must still match the config for an entry to apply.
func identity(p config.Provider) (typ, baseURL string) {
	typ = cmp.Or(p.Type, config.ProviderOpenAI)
	if u, err := url.Parse(p.BaseURL); err == nil {
		u.User, u.RawQuery, u.Fragment = nil, "", ""
		baseURL = strings.TrimRight(u.String(), "/")
	}
	return typ, baseURL
}

func (s Store) path(name string) string { return filepath.Join(s.Dir, name+fileExt) }

// Save writes the complete list of one provider through a temporary file and a rename, so a
// reader never sees half a file. A name that is no safe file name is not cached.
func (s Store) Save(name string, p config.Provider, models []Model, now time.Time) error {
	if !ValidName(name) {
		return nil
	}
	e := Entry{Provider: name, Fetched: now.UTC(), Models: slices.Clone(models)}
	e.Type, e.BaseURL = identity(p)
	slices.SortFunc(e.Models, func(a, b Model) int { return strings.Compare(a.ID, b.ID) })
	data, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.Dir, dirMode); err != nil {
		return err
	}
	f, err := os.CreateTemp(s.Dir, tempPattern)
	if err != nil {
		return err
	}
	if err = f.Chmod(fileMode); err == nil {
		_, err = f.Write(data)
	}
	if serr := f.Sync(); err == nil {
		err = serr
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), s.path(name))
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}

// Load returns the entry of a provider of cfg. It is ignored (false) when the provider is gone
// from the config, its type or base URL changed, or the file is missing, corrupt or empty.
func (s Store) Load(cfg *config.Config, name string) (Entry, bool) {
	p, ok := cfg.Providers[name]
	if !ok || !ValidName(name) {
		return Entry{}, false
	}
	data, err := os.ReadFile(s.path(name))
	if err != nil {
		return Entry{}, false
	}
	var e Entry
	if json.Unmarshal(data, &e) != nil || e.Provider != name || len(e.Models) == 0 {
		return Entry{}, false
	}
	typ, baseURL := identity(p)
	if e.Type != typ || e.BaseURL != baseURL {
		return Entry{}, false
	}
	return e, true
}
