package tui

import (
	"path/filepath"

	"github.com/agentnative-labs/agent-cli/internal/tool"
)

const (
	phaseWaiting    = "waiting for model"
	phaseThinking   = "thinking"
	phaseResponding = "responding"
	phaseTools      = "running tools"

	toolLabelSep = ": "
	toolsUnit    = " tools"
	toolUnit     = " tool"

	verbReading    = "Reading "
	verbWriting    = "Writing "
	verbEditing    = "Editing "
	verbRunning    = "Running "
	verbDelegating = "Delegating to "
	verbGenerating = "Generating "
	verbFetching   = "Fetching "
	verbOutlining  = "Outlining "
)

// fileVerbs are the tools whose summary is a path; the activity names its base name only.
var fileVerbs = map[string]string{
	tool.ReadName:    verbReading,
	tool.WriteName:   verbWriting,
	tool.EditName:    verbEditing,
	tool.ImageName:   verbGenerating,
	tool.OutlineName: verbOutlining,
}

// toolActivity words a running tool for the agent list and the reply line. The summary of
// an agent call is "<agent>: <label>", with the model in parentheses when one was chosen.
func toolActivity(name, summary string) string {
	if verb, ok := fileVerbs[name]; ok && summary != "" {
		return verb + filepath.Base(summary)
	}
	switch {
	case summary == "":
		return name
	case name == tool.BashName:
		return verbRunning + summary
	case name == tool.AgentName:
		return verbDelegating + summary
	case name == tool.WebFetchName:
		return verbFetching + summary
	}
	return name + toolLabelSep + summary
}
