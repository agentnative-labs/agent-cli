package tui

import (
	"fmt"
	"strings"

	"github.com/semiherdogan/agent-cli/internal/config"
)

const (
	commandProfile = "/profile"
	helpProfileArg = " [NAME]"
	helpProfile    = "show the model profiles, or store NAME as the active one"

	profilePinned   = "profile is pinned to %s by the %s for this process; nothing changed"
	profileSwitched = "profile %s stored; it applies from the next agent run in every agent-cli that is not pinned"
)

func profileArg(text string) (string, bool) {
	if text == commandProfile {
		return "", true
	}
	name, ok := strings.CutPrefix(text, commandProfile+" ")
	return strings.TrimSpace(name), ok
}

// profileLines shows the profiles, or stores name as the active one unless this process is pinned.
func (m *Model) profileLines(name string) []string {
	l := m.params.Loader
	cfg, err := l.Config()
	if err != nil {
		return []string{styleWarning.Render(warningPrefix + sanitize(err.Error()))}
	}
	switch {
	case name == "":
		lines := cfg.ProfileSummary()
		for i, line := range lines {
			lines[i] = dim.Render(sanitize(line))
		}
		return lines
	case cfg.Pinned():
		return []string{dim.Render(sanitize(fmt.Sprintf(profilePinned, cfg.Active, cfg.ActiveSource)))}
	}
	if err := config.SwitchProfile(l.ConfigPath, l.StateDir, name); err != nil {
		return []string{styleWarning.Render(warningPrefix + sanitize(err.Error()))}
	}
	m.reducer.meter.Profile = sanitize(name)
	return []string{dim.Render(sanitize(fmt.Sprintf(profileSwitched, name)))}
}
