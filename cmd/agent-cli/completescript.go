package main

import (
	"fmt"
	"io"
	"strings"
)

const (
	// chatKey names the bare invocation in the scripts; no subcommand starts with a dash.
	chatKey = "-"

	doubleDash  = flagPrefix + flagPrefix
	maxShellArg = 1
)

// flagWord is the form the usage text shows: two dashes for a name, one for a letter.
func flagWord(name string) string {
	if len(name) == 1 {
		return flagPrefix + name
	}
	return doubleDash + name
}

func specKey(s cmdSpec) string {
	if s.name == cmdChat {
		return chatKey
	}
	return s.name
}

func allSpecs() []cmdSpec {
	return append([]cmdSpec{chatSpec}, commandSpecs...)
}

// shellQuote single-quotes s for both shells.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func flagKindCases() string {
	var b strings.Builder
	for _, s := range allSpecs() {
		for _, f := range s.flags {
			if f.value != kindNone {
				fmt.Fprintf(&b, "    \"%s %s\") _agent_cli_kind=%s ;;\n", specKey(s), f.name, f.value)
			}
		}
	}
	return b.String()
}

func argKindCases() string {
	var b strings.Builder
	for _, s := range allSpecs() {
		if s.arg != kindNone {
			fmt.Fprintf(&b, "    \"%s\") _agent_cli_kind=%s ;;\n", specKey(s), s.arg)
		}
	}
	return b.String()
}

func bashFlagWords() string {
	var b strings.Builder
	for _, s := range allSpecs() {
		var words []string
		for _, f := range s.flags {
			words = append(words, flagWord(f.name))
		}
		fmt.Fprintf(&b, "    \"%s\") _agent_cli_flagwords=\"%s\" ;;\n", specKey(s), strings.Join(words, " "))
	}
	return b.String()
}

func zshFlagItems() string {
	var b strings.Builder
	for _, s := range allSpecs() {
		var items []string
		for _, f := range s.flags {
			items = append(items, shellQuote(flagWord(f.name)+":"+f.help))
		}
		fmt.Fprintf(&b, "    \"%s\") items=(%s) ;;\n", specKey(s), strings.Join(items, " "))
	}
	return b.String()
}

func commandNames() string {
	var names []string
	for _, s := range commandSpecs {
		names = append(names, s.name)
	}
	return strings.Join(names, " ")
}

func zshCommandItems() string {
	var items []string
	for _, s := range commandSpecs {
		items = append(items, shellQuote(s.name+":"+s.help))
	}
	return strings.Join(items, " ")
}

// completionScript renders the script of shell from the table; ok is false for an unknown shell.
func completionScript(shell string) (script string, ok bool) {
	pairs := []string{
		"@@FLAG_KINDS@@", flagKindCases(),
		"@@ARG_KINDS@@", argKindCases(),
		"@@KIND_DIR@@", string(kindDir),
		"@@KIND_SHELL@@", string(kindShell),
		"@@SHELLS@@", strings.Join(shellNames, " "),
		"@@CHAT_KEY@@", chatKey,
		"@@COMPLETE@@", cmdComplete,
		"@@FLAG_CWD@@", flagCwd,
		"@@FLAG_PROFILE@@", flagProfile,
		"@@KIND_SESSION@@", string(kindSession),
	}
	var tmpl string
	switch shell {
	case shellBash:
		tmpl = bashScript
		pairs = append(pairs, "@@COMMANDS@@", commandNames(), "@@FLAG_WORDS@@", bashFlagWords())
	case shellZsh:
		tmpl = zshScript
		pairs = append(pairs, "@@COMMANDS@@", zshCommandItems(), "@@FLAG_ITEMS@@", zshFlagItems())
	default:
		return "", false
	}
	return strings.NewReplacer(pairs...).Replace(tmpl), true
}

func completionCommand(args []string, stdout, stderr io.Writer) int {
	if len(args) != maxShellArg {
		return completionUsage(stderr)
	}
	script, ok := completionScript(args[0])
	if !ok {
		return completionUsage(stderr)
	}
	_, _ = io.WriteString(stdout, script)
	return exitOK
}

func completionUsage(stderr io.Writer) int {
	_, _ = fmt.Fprintf(stderr, "agent-cli: completion needs a shell: %s\n\n%s", strings.Join(shellNames, " or "), usage)
	return exitUsage
}
