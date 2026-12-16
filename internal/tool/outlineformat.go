package tool

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	outlineMaxSymbols   = 400
	outlineMaxSignature = 200
	outlineIndent       = "  "
	outlineScopeSep     = "."
	outlineUnknownLang  = "unknown"
	ctagsTagType        = "tag"
	// ctagsAnonPrefix starts the generated names ctags gives to anonymous entries.
	ctagsAnonPrefix = "__anon"
	cutMarker       = "..."

	outlineHeader  = "%s (%s, %d lines, %d symbols)"
	outlineNone    = "No symbols were found (unknown language, empty file or plain text); read the file directly."
	outlineMore    = "[%d more symbols not shown; read the file for the rest]"
	outlineCutNote = "[ctags output was cut at %d bytes; later symbols are missing]"
	// outlineEstimateMark precedes an end line that is guessed, not reported by ctags.
	outlineEstimateMark = "~"
	outlineEstimateNote = "Ranges marked ~ are estimates that end where the next symbol starts and may include blank lines or comments after the symbol."
	outlineStaleNote    = "Line numbers describe the file as it is now; after editing the file call outline again before relying on them."
)

// ctagsTag is the part of one JSON line the outline uses.
type ctagsTag struct {
	Type      string `json:"_type"`
	Name      string `json:"name"`
	Language  string `json:"language"`
	Kind      string `json:"kind"`
	Line      int    `json:"line"`
	End       int    `json:"end"`
	Scope     string `json:"scope"`
	ScopeKind string `json:"scopeKind"`
	Signature string `json:"signature"`
}

// excludedKinds are noise for navigation: scaffolding, imports and members that are not code to open.
var excludedKinds = map[string]bool{
	"package": true, "namespace": true, "import": true, "parameter": true, "local": true,
	"field": true, "property": true, "enumerator": true, "label": true, "externvar": true, "header": true,
}

// excludedLangKinds are kinds that are noise in one language only: PHP reports `use` imports as
// "alias", while in TypeScript an alias is a type declaration worth listing.
var excludedLangKinds = map[[2]string]bool{{"PHP", "alias"}: true}

// transparentKinds are excluded containers whose children still count as top level.
var transparentKinds = map[string]bool{"package": true, "namespace": true}

// topLevelOnlyKinds are listed only outside any listed symbol: nested ones are fields or locals.
var topLevelOnlyKinds = map[string]bool{"variable": true, "var": true}

// localScopeKinds hold locals, so everything declared inside them is left out.
var localScopeKinds = map[string]bool{"function": true, "func": true, "method": true, "member": true}

const (
	// Go reports struct fields as "member", the same word Python uses for methods.
	fieldKind      = "member"
	fieldScopeKind = "struct"
)

type placement struct {
	kept      bool
	depth     int
	qualified bool
	// parent is the index of the enclosing tag; it is meaningful only when depth is above 0.
	parent int
}

func parseCtagsTags(out []byte) []ctagsTag {
	var tags []ctagsTag
	for _, line := range bytes.Split(out, []byte("\n")) {
		var t ctagsTag
		if json.Unmarshal(line, &t) == nil && t.Type == ctagsTagType {
			tags = append(tags, t)
		}
	}
	return tags
}

// outlineText formats the header, the symbols and the notes for path as given.
func outlineText(path string, lines int, tags []ctagsTag, cut int) string {
	symbols := outlineLines(tags, lines)
	lang := outlineUnknownLang
	for _, t := range tags {
		if l := cleanField(t.Language, 0); l != "" {
			lang = l
			break
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, outlineHeader, path, lang, lines, len(symbols))
	if len(symbols) == 0 {
		return b.String() + "\n" + outlineNone
	}
	estimated := false
	for _, s := range symbols[:min(len(symbols), outlineMaxSymbols)] {
		b.WriteString("\n" + formatTag(s))
		estimated = estimated || (s.estimated && s.end > 0)
	}
	if extra := len(symbols) - outlineMaxSymbols; extra > 0 {
		fmt.Fprintf(&b, "\n"+outlineMore, extra)
	}
	if cut > 0 {
		fmt.Fprintf(&b, "\n"+outlineCutNote, cut)
	}
	if estimated {
		b.WriteString("\n" + outlineEstimateNote)
	}
	return b.String() + "\n" + outlineStaleNote
}

// listedTag is a tag that is listed, with its place and its end line (0 when there is none to print).
type listedTag struct {
	tag       ctagsTag
	place     placement
	parent    int // index in the listed symbols of the enclosing one, -1 for none
	end       int
	estimated bool
	// last is the end the symbol is taken to have even when none is printed; children are capped by it.
	last int
}

// outlineLines places every tag under its scope and returns the ones worth listing, in line
// order, with their end lines. The estimate runs before the symbol maximum cuts the list.
func outlineLines(tags []ctagsTag, total int) []listedTag {
	// Nesting and estimates follow line order, whatever order the parser emitted.
	tags = slices.Clone(tags)
	slices.SortStableFunc(tags, func(a, b ctagsTag) int { return cmp.Compare(a.Line, b.Line) })
	placed := make([]placement, len(tags))
	listedAt := make([]int, len(tags))
	latest := map[string]int{}
	var listed []listedTag
	for i, t := range tags {
		placed[i] = placeTag(tags, placed, latest, t)
		latest[scopeKey(t.Kind, t.Name)] = i
		if placed[i].kept {
			parent := -1
			if placed[i].depth > 0 {
				parent = listedAt[placed[i].parent]
			}
			listedAt[i] = len(listed)
			listed = append(listed, listedTag{tag: t, place: placed[i], parent: parent})
		}
	}
	estimateEnds(listed, total)
	return listed
}

// estimateEnds gives a symbol without an end line from ctags the line before the next listed
// symbol at the same or a shallower depth, or the last line of the file. A walk from the end keeps,
// per depth, the start of the nearest following symbol that is at most that deep. A second walk,
// parents first, caps an estimate by its enclosing symbol (see parentLimit).
func estimateEnds(listed []listedTag, total int) {
	maxDepth := 0
	for _, l := range listed {
		maxDepth = max(maxDepth, l.place.depth)
	}
	next := make([]int, maxDepth+1)
	for d := range next {
		next[d] = total + 1
	}
	for i := len(listed) - 1; i >= 0; i-- {
		l := &listed[i]
		if l.tag.End >= l.tag.Line {
			l.last = l.tag.End
		} else {
			l.last, l.estimated = max(next[l.place.depth]-1, l.tag.Line), true
		}
		for d := l.place.depth; d <= maxDepth; d++ {
			next[d] = l.tag.Line
		}
	}
	for i := range listed {
		l := &listed[i]
		if l.estimated && l.parent >= 0 {
			l.last = max(l.tag.Line, min(l.last, parentLimit(listed[l.parent], l.tag.Line)))
		}
		// An estimate that does not pass the start line is not printed.
		if !l.estimated || l.last > l.tag.Line {
			l.end = l.last
		}
	}
}

// parentLimit is the last line an estimated child starting at start may end on: the parent's end,
// or one line before a real parent end, which is the line of its closing brace, when the child
// still starts at or before that line.
func parentLimit(p listedTag, start int) int {
	if !p.estimated && p.last-1 >= start {
		return p.last - 1
	}
	return p.last
}

func scopeKey(kind, name string) string { return kind + "\x00" + name }

func skippedTag(t ctagsTag) bool {
	return t.Line <= 0 || t.Name == "" || excludedKinds[t.Kind] || excludedLangKinds[[2]string{t.Language, t.Kind}] || strings.HasPrefix(t.Name, ctagsAnonPrefix) ||
		localScopeKinds[t.ScopeKind] || (t.Kind == fieldKind && t.ScopeKind == fieldScopeKind)
}

func placeTag(tags []ctagsTag, placed []placement, latest map[string]int, t ctagsTag) placement {
	if skippedTag(t) {
		return placement{}
	}
	if t.Scope == "" {
		return placement{kept: true}
	}
	parent, ok := findScope(latest, t)
	switch {
	case !ok:
		return placement{kept: true, qualified: true}
	case placed[parent].kept:
		if topLevelOnlyKinds[t.Kind] {
			return placement{}
		}
		// A Go method sits after its struct, not inside it: it is flat with the scope as a prefix.
		if !within(tags[parent], t.Line) {
			return placement{kept: true, qualified: true}
		}
		return placement{kept: true, depth: placed[parent].depth + 1, parent: parent}
	case transparentKinds[tags[parent].Kind]:
		return placement{kept: true}
	}
	return placement{}
}

// within reports whether line lies in the parent's range; a parent without a real end holds anything after it.
func within(parent ctagsTag, line int) bool {
	return parent.End < parent.Line || (line >= parent.Line && line <= parent.End)
}

// findScope finds the nearest earlier tag a tag's scope names. The scope is a qualified name whose
// separator depends on the language, so only its last identifier is compared with the name.
func findScope(latest map[string]int, t ctagsTag) (int, bool) {
	if i, ok := latest[scopeKey(t.ScopeKind, t.Scope)]; ok {
		return i, true
	}
	last := t.Scope
	if i := strings.LastIndexFunc(last, func(r rune) bool { return !isIdentRune(r) }); i >= 0 {
		_, size := utf8.DecodeRuneInString(last[i:])
		last = last[i+size:]
	}
	i, ok := latest[scopeKey(t.ScopeKind, last)]
	return i, ok
}

func isIdentRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '$'
}

func formatTag(l listedTag) string {
	t, p := l.tag, l.place
	name := cleanField(t.Name, 0)
	if p.qualified {
		name = cleanField(t.Scope, 0) + outlineScopeSep + name
	}
	span := strconv.Itoa(t.Line)
	switch {
	case l.end > 0 && l.estimated:
		span += "-" + outlineEstimateMark + strconv.Itoa(l.end)
	case l.end > 0:
		span += "-" + strconv.Itoa(l.end)
	}
	return span + "  " + strings.Repeat(outlineIndent, p.depth) + cleanField(t.Kind, 0) + " " + name +
		cleanField(t.Signature, outlineMaxSignature)
}

// cleanField strips control characters and invalid UTF-8 from text that comes from file content
// and cuts it after limit runes (0 means no cut).
func cleanField(s string, limit int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, string(utf8.RuneError)))
	if r := []rune(s); limit > 0 && len(r) > limit {
		return string(r[:limit]) + cutMarker
	}
	return s
}

func countLines(data []byte) int {
	n := bytes.Count(data, []byte("\n"))
	if len(data) > 0 && data[len(data)-1] != '\n' {
		n++
	}
	return n
}
