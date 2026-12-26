package tui

import (
	"fmt"
	"strings"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/config"
)

const (
	commandProfile = "/profile"
	// profileProjectFlag before NAME stores it for the chat's project instead of machine-wide.
	profileProjectFlag    = "--project"
	commandProfileProject = commandProfile + argSep + profileProjectFlag
	helpProfileArg        = " [--project] [NAME]"
	helpProfile           = "show the model profiles, or store NAME as the active one (--project: for this project)"

	profilePinned          = "profile is pinned to %s by the %s for this process; nothing changed"
	profileSwitched        = "profile %s stored; it applies from the next agent run in every agent-cli that is not pinned"
	profileProjectSwitched = "profile %s stored for project %s; it applies from the next agent run here"
	profileProjectWins     = "this project uses profile %s from project state; use " + commandProfileProject + " %s to change it here"
	profileProjectUsage    = "usage: " + commandProfileProject + " NAME"
)

func profileArg(text string) (string, bool) {
	if text == commandProfile {
		return "", true
	}
	name, ok := strings.CutPrefix(text, commandProfile+" ")
	return strings.TrimSpace(name), ok
}

// profileLines shows the profiles, or stores name as the active one machine-wide or, after
// the project flag, for the chat's project, unless this process is pinned.
func (m *Model) profileLines(arg string) []string {
	l := m.params.Loader
	cfg, err := l.Config()
	if err != nil {
		return warningLines(err)
	}
	name, project := strings.CutPrefix(arg, profileProjectFlag)
	if project && name != "" && !strings.HasPrefix(name, argSep) {
		name, project = arg, false
	}
	name = strings.TrimSpace(name)
	switch {
	case arg == "":
		lines := cfg.ProfileSummary()
		for i, line := range lines {
			lines[i] = dim.Render(sanitize(line))
		}
		return lines
	case cfg.Pinned():
		return dimLines(fmt.Sprintf(profilePinned, cfg.Active, cfg.ActiveSource))
	case project && name == "":
		return dimLines(profileProjectUsage)
	case project:
		root := agent.ProjectRoot(l.Cwd)
		if err := config.SwitchProjectProfile(l.ConfigPath, l.StateDir, root, name); err != nil {
			return warningLines(err)
		}
		m.reducer.meter.Profile = sanitize(name)
		return dimLines(fmt.Sprintf(profileProjectSwitched, name, root))
	}
	if err := config.SwitchProfile(l.ConfigPath, l.StateDir, name); err != nil {
		return warningLines(err)
	}
	// The project's own choice still wins here, so the meter keeps showing it.
	if cfg, err := l.Config(); err == nil && cfg.ActiveSource == config.SourceProject {
		return dimLines(fmt.Sprintf(profileProjectWins, cfg.Active, name))
	}
	m.reducer.meter.Profile = sanitize(name)
	return dimLines(fmt.Sprintf(profileSwitched, name))
}

func warningLines(err error) []string {
	return []string{styleWarning.Render(warningPrefix + sanitize(err.Error()))}
}

func dimLines(text string) []string {
	return []string{dim.Render(sanitize(text))}
}
