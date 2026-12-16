package tool

import (
	"bytes"
	"encoding/json"
	"fmt"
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

	outlineHeader    = "%s (%s, %d lines, %d symbols)"
	outlineNone      = "No symbols were found (unknown language, empty file or plain text); read the file directly."
	outlineMore      = "[%d more symbols not shown; read the file for the rest]"
	outlineCutNote   = "[ctags output was cut at %d bytes; later symbols are missing]"
	outlineStaleNote = "Line numbers describe the file as it is now; after editing the file call outline again before relying on them."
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
	symbols := outlineLines(tags)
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
	for _, s := range symbols[:min(len(symbols), outlineMaxSymbols)] {
		b.WriteString("\n" + s)
	}
	if extra := len(symbols) - outlineMaxSymbols; extra > 0 {
		fmt.Fprintf(&b, "\n"+outlineMore, extra)
	}
	if cut > 0 {
		fmt.Fprintf(&b, "\n"+outlineCutNote, cut)
	}
	return b.String() + "\n" + outlineStaleNote
}

// outlineLines places every tag under its scope and formats the ones worth listing, in source order.
func outlineLines(tags []ctagsTag) []string {
	placed := make([]placement, len(tags))
	latest := map[string]int{}
	var lines []string
	for i, t := range tags {
		placed[i] = placeTag(tags, placed, latest, t)
		latest[scopeKey(t.Kind, t.Name)] = i
		if placed[i].kept {
			lines = append(lines, formatTag(t, placed[i]))
		}
	}
	return lines
}

func scopeKey(kind, name string) string { return kind + "\x00" + name }

func skippedTag(t ctagsTag) bool {
	return t.Line <= 0 || t.Name == "" || excludedKinds[t.Kind] || strings.HasPrefix(t.Name, ctagsAnonPrefix) ||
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
		return placement{kept: true, depth: placed[parent].depth + 1}
	case transparentKinds[tags[parent].Kind]:
		return placement{kept: true}
	}
	return placement{}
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

func formatTag(t ctagsTag, p placement) string {
	name := cleanField(t.Name, 0)
	if p.qualified {
		name = cleanField(t.Scope, 0) + outlineScopeSep + name
	}
	span := strconv.Itoa(t.Line)
	if t.End >= t.Line {
		span += "-" + strconv.Itoa(t.End)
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
