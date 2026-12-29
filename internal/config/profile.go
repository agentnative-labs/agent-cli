package config

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"iter"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
)

const (
	// EnvProfile pins the active profile for the processes that inherit it.
	EnvProfile = "AGENT_CLI_PROFILE"

	// Sources of the active profile, in order of precedence.
	SourceFlag    = "flag"
	SourceEnv     = "environment"
	SourceProject = "project state"
	SourceState   = "state file"
	SourceConfig  = "config default"
	SourceNone    = "none"

	// profileStateFile holds the machine-local profile choice, one name on one line.
	profileStateFile = "profile"
	stateTempPattern = ".profile-*"
	stateDirMode     = 0o700
	sourceRequested  = "requested"
	noProfiles       = "none"

	errUnknownProfile = "profile %q (%s) does not exist; available: %s"
	// staleStoredWarning names the stored file (and, for a project, its root) whose name is unknown.
	staleStoredWarning = "profile %q in %s does not exist and is ignored; available: %s"
)

// StateDir returns $XDG_STATE_HOME/agent-cli, falling back to ~/.local/state.
func StateDir() (string, error) {
	return xdgDir(envXDGState, ".local/state")
}

// checkNames rejects profile and alias names that could not be typed as a model reference.
func (c *Config) checkNames() error {
	err := checkSection("models", maps.Keys(c.Models))
	err = cmp.Or(err, checkSection("profiles", maps.Keys(c.Profiles)))
	for name, aliases := range c.Profiles {
		err = cmp.Or(err, checkSection("profiles."+name, maps.Keys(aliases)))
	}
	return err
}

func checkSection(section string, names iter.Seq[string]) error {
	for name := range names {
		if name == "" || strings.Contains(name, refSeparator) || strings.ContainsFunc(name, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
			return fmt.Errorf("%s: name %q must not be empty or contain whitespace, a slash or control characters", section, name)
		}
	}
	return nil
}

// checkProfiles expands profile values naming a models alias, rejects those that then are not
// full references and warns about profiles lacking an alias another one defines, since
// switching to them breaks agents.
func (c *Config) checkProfiles() error {
	all := map[string]bool{}
	for _, aliases := range c.Profiles {
		for a := range aliases {
			all[a] = true
		}
	}
	for _, name := range c.ProfileNames() {
		aliases := c.Profiles[name]
		var missing []string
		for _, a := range slices.Sorted(maps.Keys(all)) {
			v, ok := aliases[a]
			// One step only: a models value is never looked up again, so there are no chains or cycles.
			full, isModel := c.Models[v]
			// The error for an expanded value names the models entry, where the user has to fix it.
			written := v
			if isModel {
				v, aliases[a] = full, full
			}
			provider, id, isRef := strings.Cut(v, refSeparator)
			switch {
			case !ok:
				missing = append(missing, a)
			case !isModel && all[v]:
				return fmt.Errorf("profiles.%s.%s: %q names a profile alias; profile values must be a models alias or a provider/model-id reference", name, a, v)
			case (!isRef || provider == "" || id == "") && isModel:
				return fmt.Errorf("models.%s: %q is not in provider/model-id form (used by profiles.%s.%s)", written, v, name, a)
			case !isRef || provider == "" || id == "":
				return fmt.Errorf("profiles.%s.%s: %q is not in provider/model-id form", name, a, v)
			}
		}
		if len(missing) > 0 {
			c.Warnings = append(c.Warnings, fmt.Sprintf("profile %s lacks %s, which other profiles define", name, strings.Join(missing, ", ")))
		}
	}
	return c.checkProfile(c.Profile, SourceConfig)
}

func (c *Config) ProfileNames() []string {
	return slices.Sorted(maps.Keys(c.Profiles))
}

func (c *Config) available() string {
	if len(c.Profiles) == 0 {
		return noProfiles
	}
	return strings.Join(c.ProfileNames(), ", ")
}

// checkProfile accepts an empty name, meaning no profile.
func (c *Config) checkProfile(name, source string) error {
	if _, ok := c.Profiles[name]; name != "" && !ok {
		return fmt.Errorf(errUnknownProfile, name, source, c.available())
	}
	return nil
}

// Pinned reports whether the active profile was fixed for this process by flag or
// environment, which wins over the state file.
func (c *Config) Pinned() bool {
	return c.ActiveSource == SourceFlag || c.ActiveSource == SourceEnv
}

// SelectProfile sets the active profile from flag, else the environment, else the project
// state of projectRoot, else the state file in stateDir, else the config default. An empty
// stateDir skips both stored sources, an empty projectRoot the project one. An unknown
// stored name is only a warning, so a stale state file cannot stop the tool.
func (c *Config) SelectProfile(flag, stateDir, projectRoot string) error {
	name, source := flag, SourceFlag
	if name == "" {
		name, source = os.Getenv(EnvProfile), SourceEnv
	}
	if name != "" {
		if err := c.checkProfile(name, source); err != nil {
			return err
		}
		c.Active, c.ActiveSource = name, source
		return nil
	}
	if stateDir != "" && projectRoot != "" && c.selectProject(stateDir, projectRoot) {
		return nil
	}
	if stateDir != "" {
		path := filepath.Join(stateDir, profileStateFile)
		data, err := os.ReadFile(path)
		if c.selectStored(strings.TrimSpace(string(data)), err, SourceState, path, "") {
			return nil
		}
	}
	c.Active, c.ActiveSource = c.Profile, SourceConfig
	if c.Profile == "" {
		c.ActiveSource = SourceNone
	}
	return nil
}

// selectStored makes name, read from path with err, the active profile from source and
// reports whether it did; suffix ends every warning it adds.
func (c *Config) selectStored(name string, err error, source, path, suffix string) bool {
	switch {
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		c.Warnings = append(c.Warnings, err.Error()+suffix)
	case name == "":
	case c.checkProfile(name, source) != nil:
		c.Warnings = append(c.Warnings, fmt.Sprintf(staleStoredWarning, name, path+suffix, c.available()))
	default:
		c.Active, c.ActiveSource = name, source
		return true
	}
	return false
}

// Aliases lists the aliases of the active profile and of models, sorted and deduplicated.
func (c *Config) Aliases() []string {
	names := slices.AppendSeq(slices.Collect(maps.Keys(c.Models)), maps.Keys(c.Profiles[c.Active]))
	slices.Sort(names)
	return slices.Compact(names)
}

// SwitchProfile checks name against the config at path and stores it in stateDir with an
// atomic write, so every process that is not pinned uses it from its next agent run.
func SwitchProfile(path, stateDir, name string) error {
	if err := checkRequested(path, name); err != nil {
		return err
	}
	return writeStateFile(filepath.Join(stateDir, profileStateFile), name+"\n")
}

// checkRequested checks name against the config at path.
func checkRequested(path, name string) error {
	cfg, err := Load(path)
	if err != nil {
		return err
	}
	return cfg.checkProfile(name, sourceRequested)
}

// writeStateFile replaces file with content through a temporary file in the same directory,
// so a concurrent reader sees the old or the new content, never a partial one.
func writeStateFile(file, content string) error {
	dir := filepath.Dir(file)
	if err := os.MkdirAll(dir, stateDirMode); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, stateTempPattern)
	if err != nil {
		return err
	}
	_, err = f.WriteString(content)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), file)
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}

// ClearProfile removes the stored profile; a missing file is not an error.
func ClearProfile(stateDir string) error {
	if err := os.Remove(filepath.Join(stateDir, profileStateFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// ActiveLine names the active profile and where the choice came from.
func (c *Config) ActiveLine() string {
	return fmt.Sprintf("profile: %s (%s)", cmp.Or(c.Active, noProfiles), c.ActiveSource)
}

// ProfileSummary is ActiveLine followed by every profile with its aliases, the active one marked.
func (c *Config) ProfileSummary() []string {
	lines := []string{c.ActiveLine()}
	for _, name := range c.ProfileNames() {
		mark := "  "
		if name == c.Active {
			mark = "* "
		}
		lines = append(lines, mark+name)
		aliases := c.Profiles[name]
		for _, a := range slices.Sorted(maps.Keys(aliases)) {
			lines = append(lines, fmt.Sprintf("    %s: %s", a, aliases[a]))
		}
	}
	return lines
}
