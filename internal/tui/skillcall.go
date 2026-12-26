package tui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/skill"
)

const (
	// commandSkill starts a message that carries a skill; the name follows it without a separator.
	commandSkill = "/skill:"
	helpSkillArg = "NAME [MESSAGE]"
	helpSkill    = "send MESSAGE with the instructions of skill NAME attached"

	skillUnknown = "unknown skill %q; nothing was sent"
	skillNoName  = "no skill name after " + commandSkill + "; nothing was sent"

	// The wrapper of a skill body in the prompt; replay recognises it byte for byte.
	skillIntro    = "The user invoked the skill below; follow its instructions for the message that follows it, or for this request when none follows."
	skillOpenTag  = "<skill"
	skillAttrName = " name="
	skillAttrPath = " path="
	skillAttrSize = " bytes="
	skillTagEnd   = ">"
	skillCloseTag = "</skill>"
	// skillGap is the blank line that separates the parts of an expanded prompt.
	skillGap = "\n\n"
)

// skillCallText is one call as typed: the name ends at the first whitespace, the message is the rest.
type skillCallText struct{ name, message string }

// skillCalls splits text at its calls: "/skill:" at the start of the text or of a line that
// follows a blank line. A call's message runs to the next call; text before the first is preamble.
func skillCalls(text string) (preamble string, calls []skillCallText) {
	var starts []int
	blank := true
	for pos := 0; pos < len(text); {
		line, _, _ := strings.Cut(text[pos:], newline)
		if blank && strings.HasPrefix(line, commandSkill) {
			starts = append(starts, pos)
		}
		blank = strings.TrimSpace(line) == ""
		pos += len(line) + len(newline)
	}
	if len(starts) == 0 {
		return text, nil
	}
	for i, start := range starts {
		end := len(text)
		if i+1 < len(starts) {
			end = starts[i+1]
		}
		rest := text[start+len(commandSkill) : end]
		nameEnd := strings.IndexFunc(rest, unicode.IsSpace)
		if nameEnd < 0 {
			nameEnd = len(rest)
		}
		calls = append(calls, skillCallText{rest[:nameEnd], strings.TrimSpace(rest[nameEnd:])})
	}
	return strings.TrimRightFunc(text[:starts[0]], unicode.IsSpace), calls
}

// skillPrompt is what the model gets for one call: the block, then the message. The body's
// length in bytes is part of the opening tag, so recognising the block never depends on the body.
func skillPrompt(message string, s skill.Skill) string {
	block := skillIntro + newline + skillOpenTag +
		skillAttrName + strconv.Quote(s.Name) + skillAttrPath + strconv.Quote(s.Path) +
		skillAttrSize + strconv.Quote(strconv.Itoa(len(s.Body))) + skillTagEnd + newline +
		s.Body + newline + skillCloseTag
	if message == "" {
		return block
	}
	return block + skillGap + message
}

// expandSkill puts every invoked skill into the prompt of t while the shown text stays as typed.
// It returns a notice, and leaves t alone, when any call names no known skill.
func (m *Model) expandSkill(t *userTurn) []string {
	preamble, calls := skillCalls(t.text)
	if calls == nil {
		return nil
	}
	skills, err := m.loadSkills()
	if err != nil {
		return []string{styleWarning.Render(warningPrefix + sanitize(err.Error()))}
	}
	var parts []string
	if preamble != "" {
		parts = append(parts, preamble)
	}
	for _, c := range calls {
		i := slices.IndexFunc(skills, func(s skill.Skill) bool { return s.Name == c.name })
		switch {
		case c.name == "":
			return []string{styleWarning.Render(warningPrefix + skillNoName)}
		case i < 0:
			return []string{styleWarning.Render(warningPrefix + sanitize(fmt.Sprintf(skillUnknown, c.name)))}
		}
		parts = append(parts, skillPrompt(c.message, skills[i]))
	}
	// The image path lines that compose appended stay at the end.
	t.prompt = strings.Join(parts, skillGap) + t.prompt[len(t.text):]
	return nil
}

// loadSkills reads the skills fresh, hidden ones included, without Loader.Load and its side effects.
func (m *Model) loadSkills() ([]skill.Skill, error) {
	l := m.params.Loader
	if l == nil {
		return nil, nil
	}
	cfg, err := l.Config()
	if err != nil {
		return nil, err
	}
	return agent.Load(cfg, l.Home, l.Cwd).Skills, nil
}

func skillCompletions(skills []skill.Skill) []completion {
	names, descs := make([]string, len(skills)), make([]string, len(skills))
	for i, s := range skills {
		names[i], descs[i] = s.Name, s.Description
	}
	return nameCompletions(commandSkill, names, descs)
}

// skillShortForm shows a stored user message as the user typed it, the inverse of expandSkill:
// text before the first block stays as is, each block becomes "/skill:NAME", and the text after
// it up to the next block is that call's message, joined to the name by a space.
func skillShortForm(content string) string {
	start, end, name, ok := findSkillBlock(content, 0)
	if !ok {
		return content
	}
	var b strings.Builder
	b.WriteString(content[:start])
	for ok {
		b.WriteString(commandSkill + name)
		next, nextEnd, nextName, more := findSkillBlock(content, end)
		after, gap := content[end:], ""
		if more {
			// A following block always sits after skillGap.
			after, gap = content[end:next-len(skillGap)], skillGap
		}
		if message, cut := strings.CutPrefix(after, skillGap); cut && message != "" {
			b.WriteString(argSep + message)
		} else {
			b.WriteString(after)
		}
		b.WriteString(gap)
		end, name, ok = nextEnd, nextName, more
	}
	return b.String()
}

// findSkillBlock finds the first whole block from from on that starts the text or follows
// skillGap. The scan restarts after a block, so a body is skipped by its declared length.
func findSkillBlock(s string, from int) (start, end int, name string, ok bool) {
	header := skillIntro + newline + skillOpenTag
	for {
		i := strings.Index(s[from:], header)
		if i < 0 {
			return 0, 0, "", false
		}
		start = from + i
		if start == 0 || strings.HasSuffix(s[:start], skillGap) {
			if end, name, ok = skillBlockEnd(s, start+len(header)); ok {
				return start, end, name, true
			}
		}
		from = start + 1
	}
}

// skillBlockEnd parses the attributes after the open tag at pos and returns where the block ends.
func skillBlockEnd(s string, pos int) (int, string, bool) {
	rest := s[pos:]
	var attrs []string
	for _, key := range []string{skillAttrName, skillAttrPath, skillAttrSize} {
		after, ok := strings.CutPrefix(rest, key)
		quoted, err := strconv.QuotedPrefix(after)
		if !ok || err != nil {
			return 0, "", false
		}
		value, _ := strconv.Unquote(quoted)
		attrs, rest = append(attrs, value), after[len(quoted):]
	}
	size, err := strconv.Atoi(attrs[2])
	rest, ok := strings.CutPrefix(rest, skillTagEnd+newline)
	if err != nil || !ok || size < 0 || size > len(rest) {
		return 0, "", false
	}
	if rest, ok = strings.CutPrefix(rest[size:], newline+skillCloseTag); !ok {
		return 0, "", false
	}
	return len(s) - len(rest), attrs[0], true
}
