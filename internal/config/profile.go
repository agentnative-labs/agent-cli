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
	SourceFlag   = "flag"
	SourceEnv    = "environment"
	SourceState  = "state file"
	SourceConfig = "config default"
	SourceNone   = "none"

	// profileStateFile holds the machine-local profile choice, one name on one line.
	profileStateFile = "profile"
	stateTempPattern = ".profile-*"
	stateDirMode     = 0o700
	noProfiles       = "none"

	errUnknownProfile = "profile %q (%s) does not exist; available: %s"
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

// checkProfiles rejects profile values that are not full references and warns about
// profiles lacking an alias another one defines, since switching to them breaks agents.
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
			_, isModel := c.Models[v]
			provider, id, isRef := strings.Cut(v, refSeparator)
			switch {
			case !ok:
				missing = append(missing, a)
			case all[v] || isModel:
				return fmt.Errorf("profiles.%s.%s: %q names an alias; profile values must be provider/model-id references", name, a, v)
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

// SelectProfile sets the active profile from flag, else the environment, else the state
// file in stateDir (empty skips it), else the config default. An unknown stored name is
// only a warning, so a stale state file cannot stop the tool.
func (c *Config) SelectProfile(flag, stateDir string) error {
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
	if stateDir != "" {
		path := filepath.Join(stateDir, profileStateFile)
		data, err := os.ReadFile(path)
		name := strings.TrimSpace(string(data))
		switch {
		case err != nil && !errors.Is(err, fs.ErrNotExist):
			c.Warnings = append(c.Warnings, err.Error())
		case name == "":
		case c.checkProfile(name, SourceState) != nil:
			c.Warnings = append(c.Warnings, fmt.Sprintf("profile %q in %s does not exist and is ignored; available: %s", name, path, c.available()))
		default:
			c.Active, c.ActiveSource = name, SourceState
			return nil
		}
	}
	c.Active, c.ActiveSource = c.Profile, SourceConfig
	if c.Profile == "" {
		c.ActiveSource = SourceNone
	}
	return nil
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
	cfg, err := Load(path)
	if err != nil {
		return err
	}
	if err := cfg.checkProfile(name, "requested"); err != nil {
		return err
	}
	if err := os.MkdirAll(stateDir, stateDirMode); err != nil {
		return err
	}
	f, err := os.CreateTemp(stateDir, stateTempPattern)
	if err != nil {
		return err
	}
	_, err = f.WriteString(name + "\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), filepath.Join(stateDir, profileStateFile))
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
