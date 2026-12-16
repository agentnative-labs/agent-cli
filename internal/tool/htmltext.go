package tool

import (
	"html"
	"net/url"
	"strings"
	"unicode/utf8"
)

const (
	tagOpen      = '<'
	tagClose     = '>'
	tagSlash     = '/'
	attrAssign   = '='
	quoteDouble  = '"'
	quoteSingle  = '\''
	fragmentMark = "#"
	commentOpen  = "<!--"
	commentClose = "-->"
	closeTagOpen = "</"
	selfClose    = "/"
	listPrefix   = "- "
	headingMark  = "#"
	linkOpen     = " ("
	linkClose    = ")"
	titleGap     = "\n\n"
	attrHref     = "href"
	attrAlt      = "alt"
	attrAria     = "aria-label"
	attrTitle    = "title"
	tagImg       = "img"
	schemeHTTP   = "http"
	schemeHTTPS  = "https"

	tagHead  = "head"
	tagSVG   = "svg"
	tagTitle = "title"
	tagBR    = "br"
	tagLI    = "li"
	tagP     = "p"
	tagPre   = "pre"
	tagA     = "a"
	tagTD    = "td"
	tagTH    = "th"

	headingPrefix = 'h'
	headingMin    = '1'
	headingMax    = '6'
	headingLen    = 2
	// maxNewlines keeps at most one blank line between blocks outside pre.
	maxNewlines = 2
	// closingPunct never gets a separating space before it; openingPunct none after it.
	closingPunct = ".,;:!?)]}"
	openingPunct = "([{"
	// linkMaxLen drops longer link targets: the base URL's length is the server's choice, so
	// appending it to every link would let a small page expand without bound.
	linkMaxLen = 500
)

// headContent are the elements allowed in head; any other start tag ends a head left open.
var headContent = map[string]bool{
	tagTitle: true, "meta": true, "link": true, "style": true, "script": true, "base": true, "noscript": true, "template": true,
}

// rawTags hold text, not markup, up to their closing tag; script and style are dropped, title is kept.
var rawTags = map[string]bool{"script": true, "style": true, tagTitle: true}

// hiddenTags hold markup whose text is not part of the page's readable content.
var hiddenTags = map[string]bool{"noscript": true, "template": true, tagSVG: true, tagHead: true}

var lineTags = map[string]bool{
	"div": true, "tr": true, "section": true, "article": true, "header": true, "footer": true,
	"blockquote": true, "table": true, "ul": true, "ol": true,
}

// htmlText is a single forward scan over HTML, not a parser: every step consumes input, so
// malformed markup cannot make it loop and the work stays linear in the input size.
type htmlText struct {
	src     string
	base    *url.URL
	out     []byte
	title   string
	hidden  map[string]int
	nHidden int
	pre     int
	link    *openLink
	// pending is a separating space written only if the next output is not punctuation that
	// should hug the previous word.
	pending bool
}

// openLink holds a link until its end tag; label is the text a link without visible text gets,
// from aria-label, title or an inner image's alt, in that order.
type openLink struct {
	raw, href, label string
	start            int
}

// htmlToText returns the readable text of an HTML document, the title as its first line, at most
// limit bytes long; relative links are resolved against base. cut reports that text was dropped.
func htmlToText(src string, base *url.URL, limit int) (text string, cut bool) {
	c := &htmlText{src: src, base: base, hidden: map[string]int{}}
	i := 0
	// Links make the output outgrow the input, so the scan stops at the limit.
	for i < len(src) && len(c.out) < limit {
		j := strings.IndexByte(src[i:], tagOpen)
		switch {
		case j < 0:
			c.text(src[i:])
			i = len(src)
		case j > 0:
			c.text(src[i : i+j])
			i += j
		default:
			i = c.markup(i)
		}
	}
	c.closeLink()
	body := strings.TrimSpace(string(c.out))
	switch {
	case c.title == "":
		text = body
	case body == "":
		text = c.title
	default:
		text = c.title + titleGap + body
	}
	return cutText(text, limit, i < len(src))
}

// cutText shortens s to at most limit bytes on a character boundary.
func cutText(s string, limit int, cut bool) (string, bool) {
	if len(s) <= limit {
		return s, cut
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit], true
}

// markup handles the construct starting with '<' at i and returns the index after it.
func (c *htmlText) markup(i int) int {
	rest := c.src[i:]
	if strings.HasPrefix(rest, commentOpen) {
		end := strings.Index(rest[len(commentOpen):], commentClose)
		if end < 0 {
			return len(c.src)
		}
		return i + len(commentOpen) + end + len(commentClose)
	}
	start := 1
	closing := len(rest) > start && rest[start] == tagSlash
	if closing {
		start++
	}
	n := start
	for n < len(rest) && isNameByte(rest[n]) {
		n++
	}
	if n == start || !isLetter(rest[start]) {
		if !closing && len(rest) > 1 && (rest[1] == '!' || rest[1] == '?') {
			return c.skipPast(i)
		}
		c.text(string(tagOpen))
		return i + 1
	}
	end := tagEnd(rest, n)
	if end < 0 {
		return len(c.src)
	}
	name, attrs, next := strings.ToLower(rest[start:n]), rest[n:end], i+end+1
	switch {
	case closing:
		c.closeTag(name)
	case rawTags[name]:
		return c.raw(name, next)
	default:
		c.openTag(name, attrs)
	}
	return next
}

// skipPast drops a declaration or processing instruction up to its '>'.
func (c *htmlText) skipPast(i int) int {
	end := strings.IndexByte(c.src[i:], tagClose)
	if end < 0 {
		return len(c.src)
	}
	return i + end + 1
}

// tagEnd finds the '>' that ends a tag, ignoring one inside a quoted attribute value.
func tagEnd(s string, from int) int {
	var quote byte
	afterAssign := false
	for k := from; k < len(s); k++ {
		b := s[k]
		if quote != 0 {
			if b == quote {
				quote = 0
			}
			continue
		}
		switch {
		case b == tagClose:
			return k
		case afterAssign && (b == quoteDouble || b == quoteSingle):
			quote = b
		}
		if !isSpace(b) {
			afterAssign = b == attrAssign
		}
	}
	return -1
}

// raw consumes the content of a raw text element up to its closing tag.
func (c *htmlText) raw(name string, from int) int {
	for k := from; ; {
		j := strings.Index(c.src[k:], closeTagOpen)
		if j < 0 {
			c.rawContent(name, c.src[from:])
			return len(c.src)
		}
		k += j
		tail := c.src[k+len(closeTagOpen):]
		if len(tail) >= len(name) && strings.EqualFold(tail[:len(name)], name) && (len(tail) == len(name) || !isNameByte(tail[len(name)])) {
			c.rawContent(name, c.src[from:k])
			return c.skipPast(k)
		}
		k += len(closeTagOpen)
	}
}

// rawContent keeps the first title outside an SVG image; other raw content is dropped.
func (c *htmlText) rawContent(name, content string) {
	if name == tagTitle && c.title == "" && c.hidden[tagSVG] == 0 {
		c.title = strings.Join(strings.Fields(html.UnescapeString(content)), " ")
	}
}

func (c *htmlText) openTag(name, attrs string) {
	// The end tag of head is optional; a tag that cannot be head content ends it, unless it sits
	// in another hidden element inside head, such as a noscript holding an img.
	if h := c.hidden[tagHead]; h > 0 && c.nHidden == h && !headContent[name] {
		c.nHidden -= h
		c.hidden[tagHead] = 0
	}
	if hiddenTags[name] {
		if !strings.HasSuffix(strings.TrimSpace(attrs), selfClose) {
			c.hidden[name]++
			c.nHidden++
		}
		return
	}
	if c.nHidden > 0 {
		return
	}
	level := headingLevel(name)
	switch {
	case name == tagBR:
		c.newline()
	case name == tagLI:
		c.endLine()
		c.write(listPrefix)
	case name == tagP:
		c.blankLine()
	case level > 0:
		c.blankLine()
		c.write(strings.Repeat(headingMark, level) + " ")
	case name == tagPre:
		c.endLine()
		c.pre++
	case name == tagA:
		c.openLink(attrs)
	case name == tagImg:
		c.image(attrs)
	case name == tagTD, name == tagTH:
		c.space()
	case lineTags[name]:
		c.endLine()
	}
}

func (c *htmlText) closeTag(name string) {
	if hiddenTags[name] {
		if c.hidden[name] > 0 {
			c.hidden[name]--
			c.nHidden--
		}
		return
	}
	if c.nHidden > 0 {
		return
	}
	switch {
	case name == tagP, headingLevel(name) > 0:
		c.blankLine()
	case name == tagPre:
		c.pre = max(c.pre-1, 0)
		c.endLine()
	case name == tagA:
		c.closeLink()
	case lineTags[name], name == tagLI:
		c.endLine()
	}
}

func headingLevel(name string) int {
	if len(name) != headingLen || name[0] != headingPrefix || name[1] < headingMin || name[1] > headingMax {
		return 0
	}
	return int(name[1]-headingMin) + 1
}
