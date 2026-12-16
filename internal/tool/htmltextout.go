package tool

import (
	"html"
	"net/url"
	"strings"
)

// text writes a text run: entities decoded, whitespace collapsed outside pre.
func (c *htmlText) text(s string) {
	if c.nHidden > 0 {
		return
	}
	s = html.UnescapeString(s)
	if c.pre > 0 {
		c.write(s)
		return
	}
	for i := 0; i < len(s); i++ {
		if isSpace(s[i]) {
			c.space()
		} else {
			c.flushSpace(s[i])
			c.out = append(c.out, s[i])
		}
	}
}

func (c *htmlText) write(s string) {
	if s != "" {
		c.flushSpace(s[0])
	}
	c.out = append(c.out, s...)
}

// flushSpace writes a pending space before next, unless next closes or the output just opened.
func (c *htmlText) flushSpace(next byte) {
	if !c.pending {
		return
	}
	c.pending = false
	if n := len(c.out); n > 0 && !strings.ContainsRune(openingPunct, rune(c.out[n-1])) && !strings.ContainsRune(closingPunct, rune(next)) {
		c.space()
	}
}

// space adds one separating space, never at the start of a line or after another space.
func (c *htmlText) space() {
	if n := len(c.out); n > 0 && c.out[n-1] != ' ' && c.out[n-1] != '\n' {
		c.out = append(c.out, ' ')
	}
}

func (c *htmlText) trimSpaces() {
	for len(c.out) > 0 && c.out[len(c.out)-1] == ' ' {
		c.out = c.out[:len(c.out)-1]
	}
}

// trailingNewlines counts at most maxNewlines, so a long run inside pre is not rescanned per tag.
func (c *htmlText) trailingNewlines() int {
	n := 0
	for n < maxNewlines && n < len(c.out) && c.out[len(c.out)-1-n] == '\n' {
		n++
	}
	return n
}

// newline is a line break as br makes it; runs stop at one blank line.
func (c *htmlText) newline() {
	c.trimSpaces()
	if c.trailingNewlines() < maxNewlines {
		c.out = append(c.out, '\n')
	}
}

// endLine ends the current line unless the output is already at a line start.
func (c *htmlText) endLine() {
	c.trimSpaces()
	if len(c.out) > 0 && c.trailingNewlines() == 0 {
		c.out = append(c.out, '\n')
	}
}

// blankLine separates paragraphs and headings by one blank line.
func (c *htmlText) blankLine() {
	c.endLine()
	if len(c.out) > 0 && c.trailingNewlines() < maxNewlines {
		c.out = append(c.out, '\n')
	}
}

func (c *htmlText) openLink(attrs string) {
	c.closeLink()
	raw := strings.TrimSpace(html.UnescapeString(attrValue(attrs, attrHref)))
	if href := c.resolve(raw); href != "" {
		label := cleanLabel(attrValue(attrs, attrAria))
		if label == "" {
			label = cleanLabel(attrValue(attrs, attrTitle))
		}
		c.link = &openLink{raw: raw, href: href, label: label, start: len(c.out)}
	}
}

// cleanLabel decodes entities and collapses whitespace in an attribute used as text. Its result
// is final: it is written with write, never through text, which would decode it a second time.
func cleanLabel(s string) string {
	return strings.Join(strings.Fields(html.UnescapeString(s)), " ")
}

// image writes the alt text of an image outside a link; inside a link it only offers the alt as
// the link's label, so the text is not printed twice.
func (c *htmlText) image(attrs string) {
	alt := cleanLabel(attrValue(attrs, attrAlt))
	switch {
	case alt == "":
	case c.link == nil:
		c.pending = true
		c.write(alt)
		c.pending = true
	case c.link.label == "":
		c.link.label = alt
	}
}

// closeLink appends the target after the link text unless the text already says it. A link
// without text gets its label, or the bare target when it has no label either.
func (c *htmlText) closeLink() {
	l := c.link
	if l == nil {
		return
	}
	c.link = nil
	text := strings.TrimSpace(string(c.out[min(l.start, len(c.out)):]))
	tooLong := len(l.href) > linkMaxLen
	if text == "" {
		text = l.label
		if text == "" && !tooLong {
			text = l.href
		}
		if text == "" {
			return
		}
		c.pending = true
		c.write(text)
		defer func() { c.pending = true }()
	}
	if tooLong || text == l.href || text == l.raw {
		return
	}
	c.trimSpaces()
	c.write(linkOpen + l.href + linkClose)
}

// resolve returns an absolute http(s) link, or "" for an in-page anchor or any other scheme.
func (c *htmlText) resolve(raw string) string {
	if raw == "" || strings.HasPrefix(raw, fragmentMark) {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if c.base != nil {
		u = c.base.ResolveReference(u)
	}
	if u.Scheme != schemeHTTP && u.Scheme != schemeHTTPS {
		return ""
	}
	return u.String()
}

// attrValue returns the value of the named attribute in a tag's attribute text, or "".
func attrValue(attrs, want string) string {
	for i := 0; i < len(attrs); {
		for i < len(attrs) && (isSpace(attrs[i]) || attrs[i] == tagSlash) {
			i++
		}
		start := i
		for i < len(attrs) && !isSpace(attrs[i]) && attrs[i] != attrAssign && attrs[i] != tagSlash {
			i++
		}
		name := attrs[start:i]
		for i < len(attrs) && isSpace(attrs[i]) {
			i++
		}
		value := ""
		if i < len(attrs) && attrs[i] == attrAssign {
			value, i = attrRawValue(attrs, i+1)
		}
		if name != "" && strings.EqualFold(name, want) {
			return value
		}
	}
	return ""
}

// attrRawValue reads a quoted or unquoted value starting at i and returns it and the index after it.
func attrRawValue(attrs string, i int) (string, int) {
	for i < len(attrs) && isSpace(attrs[i]) {
		i++
	}
	if i < len(attrs) && (attrs[i] == quoteDouble || attrs[i] == quoteSingle) {
		quote := attrs[i]
		i++
		start := i
		for i < len(attrs) && attrs[i] != quote {
			i++
		}
		return attrs[start:i], min(i+1, len(attrs))
	}
	start := i
	for i < len(attrs) && !isSpace(attrs[i]) {
		i++
	}
	return attrs[start:i], i
}

func isSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\f'
}

func isLetter(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}

func isNameByte(b byte) bool {
	return isLetter(b) || b >= '0' && b <= '9' || b == '-'
}
