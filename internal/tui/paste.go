package tui

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
)

const (
	// A paste above either limit is shown as a placeholder in the input.
	pasteMaxLines = 5
	pasteMaxChars = 500

	pasteLinesFormat = "[Pasted text #%d +%d lines]"
	pasteCharsFormat = "[Pasted text #%d %d chars]"
)

var lineEndings = strings.NewReplacer("\r\n", "\n", "\r", "\n")

// pastedText is a long paste kept out of the input, referenced by its placeholder.
type pastedText struct {
	placeholder string
	text        string
}

// collapse keeps a long paste and returns its placeholder; ok is false for a paste that
// stays ordinary input. The text bypasses the textarea, so it is sanitised here.
func (s *attachState) collapse(content string) (placeholder string, ok bool) {
	text := sanitize(lineEndings.Replace(content))
	body := strings.TrimSuffix(text, "\n")
	lines, chars := strings.Count(body, "\n")+1, utf8.RuneCountInString(body)
	if lines <= pasteMaxLines && chars <= pasteMaxChars {
		return "", false
	}
	s.textSeq++
	if lines > 1 {
		placeholder = fmt.Sprintf(pasteLinesFormat, s.textSeq, lines)
	} else {
		placeholder = fmt.Sprintf(pasteCharsFormat, s.textSeq, chars)
	}
	s.texts = append(s.texts, pastedText{placeholder, text})
	return placeholder, true
}

// expand does not consume the pending texts: the caller may still decide not to send.
// It replaces the first occurrence of each pending placeholder by its text in one pass,
// so a pasted text that contains another placeholder is not expanded again.
func (s *attachState) expand(text string) string {
	type hit struct {
		pos int
		p   pastedText
	}
	var hits []hit
	for _, p := range s.texts {
		if pos := strings.Index(text, p.placeholder); pos >= 0 {
			hits = append(hits, hit{pos, p})
		}
	}
	slices.SortFunc(hits, func(x, y hit) int { return x.pos - y.pos })
	var b strings.Builder
	last := 0
	for _, h := range hits {
		b.WriteString(text[last:h.pos])
		b.WriteString(h.p.text)
		last = h.pos + len(h.p.placeholder)
	}
	b.WriteString(text[last:])
	return b.String()
}

// pasteText inserts the placeholder of a long paste at the cursor; a short paste goes to
// the input with normalised line endings, as the textarea would turn each CRLF into two newlines.
func (m *Model) pasteText(content string) tea.Cmd {
	if placeholder, ok := m.attach.collapse(content); ok {
		m.input.InsertString(placeholder)
		return nil
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(tea.PasteMsg{Content: lineEndings.Replace(content)})
	return cmd
}
