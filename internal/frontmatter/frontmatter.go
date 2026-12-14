// Package frontmatter splits a Markdown file into its YAML frontmatter and body.
package frontmatter

import "strings"

const delimiter = "---"

// Split returns the text between the opening and closing delimiter lines and the
// body after it. Without frontmatter, ok is false and body is the whole input.
func Split(data []byte) (front, body string, ok bool) {
	s := strings.ReplaceAll(string(data), "\r\n", "\n")
	rest, found := strings.CutPrefix(s, delimiter+"\n")
	if !found {
		return "", s, false
	}
	for i := 0; ; {
		end := strings.IndexByte(rest[i:], '\n')
		line, next := rest[i:], len(rest)
		if end >= 0 {
			line, next = rest[i:i+end], i+end+1
		}
		if strings.TrimRight(line, " \t") == delimiter {
			return rest[:i], rest[next:], true
		}
		if end < 0 {
			return "", s, false
		}
		i = next
	}
}

// Lenient reads frontmatter line by line as `key: value` pairs, with surrounding quotes
// removed from values. It is the fallback for frontmatter that strict YAML rejects,
// typically because of an unquoted colon in a description.
func Lenient(front string) map[string]string {
	fields := map[string]string{}
	for line := range strings.Lines(front) {
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		fields[strings.TrimSpace(key)] = strings.Trim(strings.TrimSpace(value), `"'`)
	}
	return fields
}

// OneLine collapses all whitespace runs, including newlines, into single spaces.
func OneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
