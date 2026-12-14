package tui

import (
	"net/url"
	"path/filepath"
	"strings"
)

const (
	fileURLScheme = "file"
	localHost     = "localhost"
	quoteSingle   = '\''
	quoteDouble   = '"'
	escapeChar    = '\\'
)

// pastedPath returns the path that a paste may name as a whole: a single line that, after
// shell unescaping, is absolute. Terminals paste a dropped or copied file this way. Only the
// shape is checked, because touching the file can block; the caller checks that it is an image.
func pastedPath(content string) (string, bool) {
	s := strings.TrimSpace(content)
	if s == "" || strings.ContainsAny(s, "\r\n") {
		return "", false
	}
	path := unshell(s)
	return path, filepath.IsAbs(path)
}

// unshell undoes the quoting a terminal applies to a pasted path: matching quotes, a
// file:// URL, or backslash escapes.
func unshell(s string) string {
	if n := len(s); n >= 2 && (s[0] == quoteSingle || s[0] == quoteDouble) && s[n-1] == s[0] {
		return s[1 : n-1]
	}
	if u, err := url.Parse(s); err == nil && u.Scheme == fileURLScheme && (u.Host == "" || u.Host == localHost) {
		return u.Path
	}
	var b strings.Builder
	escaped := false
	for _, r := range s {
		if r == escapeChar && !escaped {
			escaped = true
			continue
		}
		escaped = false
		b.WriteRune(r)
	}
	return b.String()
}
