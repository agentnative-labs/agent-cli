package tui

import (
	"strings"

	"charm.land/lipgloss/v2"
)

const (
	commandHelp = "/help"

	helpKeysSep = " or "
	helpKeys    = "keys"
	helpCmds    = "commands"
	helpNote    = keyShiftEnter + " needs a terminal that reports it (Kitty keyboard protocol); elsewhere it behaves like enter, so use " + keyCtrlJ + "."

	helpSend     = "send; while a turn runs, queue the message for the agent"
	helpSendNow  = "send the queued messages now, interrupting running tools"
	helpEmpty    = " on empty input"
	helpNewline  = "newline"
	helpAttach   = "attach an image from the clipboard"
	helpCancel   = "cancel the running turn or a waiting sign-in (from the input); queued messages return to it"
	helpCtrlC    = "cancel the running turn, or quit when idle"
	helpCtrlD    = "quit when the input is empty"
	helpList     = "agent list"
	helpEnterLst = "enter the agent list (from the last input line)"
	helpSelect   = "select an agent; scroll in the full screen view"
	helpOpen     = "open the selected agent's activity full screen"
	helpPage     = "full screen: scroll a page (home or end: top or bottom; mouse wheel too)"
	helpSwitch   = "full screen: previous or next agent"
	helpBack     = "go back to the input (full screen: esc or ctrl+c)"
	helpShowHelp = "show this help"
	helpClear    = "start a new conversation"
	helpQuit     = "quit"

	// helpHint is appended to the start-up header so the command can be found.
	helpHint = separator + commandHelp
)

// helpEntry is one "binding  description" row of the help block.
type helpEntry struct{ name, text string }

// slashCommand is one chat command; the help block and the completion menu both read this table.
type slashCommand struct{ name, arg, desc string }

var commandTable = []slashCommand{
	{commandHelp, "", helpShowHelp},
	{commandClear, "", helpClear},
	{commandAgent, helpAgentArg, helpAgent},
	{commandModel, helpModelArg, helpModel},
	{commandProfile, helpProfileArg, helpProfile},
	{commandSkill, helpSkillArg, helpSkill},
	{commandReviewed, "", helpReviewed},
	{commandLogin, helpSigninArg, helpLogin},
	{commandLogout, helpSigninArg, helpLogout},
	{commandQuit, "", helpQuit},
}

var helpBlock = append([]helpEntry{
	{helpKeys, ""},
	{keyEnter, helpSend},
	{keyEnter + helpEmpty, helpSendNow},
	{keyShiftEnter + helpKeysSep + keyCtrlJ, helpNewline},
	{keyCtrlV, helpAttach},
	{keyEsc, helpCancel},
	{keyCtrlC, helpCtrlC},
	{keyCtrlD, helpCtrlD},
	{helpList, ""},
	{keyDown, helpEnterLst},
	{keyUp + helpKeysSep + keyDown, helpSelect},
	{keyEnter, helpOpen},
	{keyPgUp + helpKeysSep + keyPgDown, helpPage},
	{keyLeft + helpKeysSep + keyRight, helpSwitch},
	{keyEsc, helpBack},
	{helpCmds, ""},
}, commandHelpRows()...)

func commandHelpRows() []helpEntry {
	rows := make([]helpEntry, len(commandTable))
	for i, c := range commandTable {
		rows[i] = helpEntry{c.name + c.arg, c.desc}
	}
	return rows
}

// helpNameWidth is the widest binding among rows with a description, so all descriptions share one column.
func helpNameWidth() int {
	w := 0
	for _, e := range helpBlock {
		if e.text != "" {
			w = max(w, lipgloss.Width(e.name))
		}
	}
	return w
}

// helpLines renders the help block, dim, one string per line.
func helpLines() []string {
	lines := make([]string, 0, len(helpBlock)+1)
	nameW := helpNameWidth()
	for _, e := range helpBlock {
		line := e.name
		if e.text != "" {
			line = indent + e.name + strings.Repeat(" ", nameW-lipgloss.Width(e.name)) + columnGap + e.text
		}
		lines = append(lines, dim.Render(line))
	}
	return append(lines, dim.Render(helpNote))
}
