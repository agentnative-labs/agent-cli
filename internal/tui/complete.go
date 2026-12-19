package tui

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
)

const (
	keyTab = "tab"

	// commandPrefix starts every slash command; argSep separates a command from its argument.
	commandPrefix = "/"
	argSep        = " "
	newline       = "\n"
)

// completion is one menu entry: text replaces the input, arg says the command takes an argument.
type completion struct {
	text, label, desc string
	arg               bool
}

// menuState is the slash command completion menu. items are the candidates for text, the input
// they were computed for; dismissed and moved (the user picked with up or down) hold until text
// changes. namesFor and names cache the argument candidates of one command, because loading
// them reads the configuration from disk.
type menuState struct {
	text      string
	items     []completion
	sel, top  int
	dismissed bool
	moved     bool
	namesFor  string
	names     []completion
}

// completions maps input text to its candidates: commands while the first word is typed, then
// the names the command takes. Leaving the argument position drops the cached names.
func (m *Model) completions(text string) []completion {
	if !strings.HasPrefix(text, commandPrefix) || strings.Contains(text, newline) {
		m.menu.namesFor, m.menu.names = "", nil
		return nil
	}
	word, arg, hasArg := strings.Cut(text, argSep)
	// A skill name follows its prefix directly; after the name comes the message, which has no candidates.
	if rest, ok := strings.CutPrefix(text, commandSkill); ok && !strings.ContainsFunc(rest, unicode.IsSpace) {
		word, arg, hasArg = commandSkill, rest, true
	}
	// The project form takes its names after the flag.
	if rest, ok := strings.CutPrefix(text, commandProfileProject+argSep); ok {
		word, arg = commandProfileProject, rest
	}
	if !hasArg {
		m.menu.namesFor, m.menu.names = "", nil
		var out []completion
		for _, c := range commandTable {
			if strings.HasPrefix(c.name, word) {
				out = append(out, completion{text: c.name, label: c.name + c.arg, desc: c.desc, arg: c.arg != ""})
			}
		}
		return out
	}
	if m.menu.namesFor != word {
		m.menu.namesFor, m.menu.names = word, m.argNames(word)
	}
	var out []completion
	for _, c := range m.menu.names {
		if strings.HasPrefix(c.label, arg) {
			out = append(out, c)
		}
	}
	return out
}

// argNames loads the names command takes, fresh and without Loader.Load (see agentCatalog).
func (m *Model) argNames(command string) []completion {
	if command == commandSkill {
		skills, _ := m.loadSkills()
		return skillCompletions(skills)
	}
	if command == commandModel {
		return m.modelCompletions()
	}
	if command == commandLogin || command == commandLogout {
		return nameCompletions(command, m.signinNames(), nil)
	}
	l := m.params.Loader
	isProfile := command == commandProfile || command == commandProfileProject
	if l == nil || command != commandAgent && !isProfile {
		return nil
	}
	if isProfile {
		cfg, err := l.Config()
		if err != nil {
			return nil
		}
		return nameCompletions(command, cfg.ProfileNames(), nil)
	}
	_, cat, err := m.agentCatalog()
	if err != nil {
		return nil
	}
	names := cat.Usable()
	descs := make([]string, len(names))
	for i, name := range names {
		descs[i] = cat.Agents[name].Description
	}
	return nameCompletions(command, names, descs)
}

// nameCompletions sanitises names and descriptions from files to one line each; descs may be nil.
// A skill name joins its prefix directly and takes a message after it.
func nameCompletions(command string, names, descs []string) []completion {
	sep, message := argSep, command == commandSkill
	if message {
		sep = ""
	}
	out := make([]completion, len(names))
	for i, name := range names {
		name = oneLine(name)
		out[i] = completion{text: command + sep + name, label: name, arg: message}
		if descs != nil {
			out[i].desc = oneLine(descs[i])
		}
	}
	return out
}

func oneLine(s string) string { return strings.Join(strings.Fields(sanitize(s)), argSep) }

// syncMenu recomputes the candidates after the input text changed; the first one is selected.
func (m *Model) syncMenu() {
	text := m.input.Value()
	if text == m.menu.text {
		return
	}
	m.menu.text, m.menu.sel, m.menu.top, m.menu.dismissed, m.menu.moved = text, 0, 0, false, false
	m.menu.items = m.completions(text)
}

func (m *Model) menuOpen() bool {
	return len(m.menu.items) > 0 && !m.menu.dismissed && !m.replaying && !m.focusList && !m.full.on() &&
		m.input.LineCount() == 1 && m.input.Column() == utf8.RuneCountInString(m.menu.text)
}

// menuKey handles a key while the menu is open and reports whether it consumed it.
func (m *Model) menuKey(msg tea.KeyPressMsg) (tea.Cmd, bool) {
	if !m.menuOpen() {
		return nil, false
	}
	switch msg.String() {
	case keyUp:
		m.menu.move(len(m.menu.items) - 1)
	case keyDown:
		m.menu.move(1)
	case keyTab:
		m.complete(true)
	case keyEnter:
		// A selection the user moved to wins over input that would run as typed.
		if m.menu.moved || !m.menu.exact() && !m.menu.typedModelRef() {
			m.complete(false)
		}
		return m.submit(), true
	case keyEsc:
		m.menu.dismissed = true
	default:
		return nil, false
	}
	return nil, true
}

// move steps the selection with wrap-around and scrolls the window to keep it visible.
func (s *menuState) move(step int) {
	s.sel = (s.sel + step) % len(s.items)
	s.top = max(min(s.top, s.sel), s.sel-menuMaxRows+1)
	s.moved = true
}

// complete replaces the input with the selected candidate; with space, a command that takes
// an argument gets the separator so its names are offered next. The skill prefix takes its
// name without one.
func (m *Model) complete(space bool) {
	c := m.menu.items[m.menu.sel]
	text := c.text
	if space && c.arg && text != commandSkill {
		text += argSep
	}
	m.input.SetValue(text)
}

// exact is whether the input already is a whole command or a whole candidate, so enter runs it as typed.
func (s *menuState) exact() bool {
	text := strings.TrimSpace(s.text)
	return slices.ContainsFunc(commandTable, func(c slashCommand) bool { return c.name == text }) ||
		slices.ContainsFunc(s.items, func(c completion) bool { return c.text == text })
}
