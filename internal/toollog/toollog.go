// Package toollog keeps an append-only, argument-free record of tool calls.
package toollog

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// FileName is the log file inside the state directory.
	FileName = "tool-usage.tsv"
	// StatusOK and StatusError are the last field of a line.
	StatusOK    = "ok"
	StatusError = "error"

	dirMode   = 0o700
	fileMode  = 0o600
	separator = "\t"
	fieldCnt  = 4
)

// Log appends to the file at Path. A nil *Log records nothing.
type Log struct{ Path string }

// New returns a log in stateDir, or nil when stateDir is empty.
func New(stateDir string) *Log {
	if stateDir == "" {
		return nil
	}
	return &Log{Path: filepath.Join(stateDir, FileName)}
}

// Record appends one line. Every error is ignored: logging must never affect a run.
// The line goes out in a single write on an O_APPEND descriptor, so concurrent
// writers do not interleave. Only names are written, never arguments or output.
func (l *Log) Record(agent, tool string, isError bool) {
	if l == nil {
		return
	}
	status := StatusOK
	if isError {
		status = StatusError
	}
	line := strings.Join([]string{time.Now().UTC().Format(time.RFC3339), clean(agent), clean(tool), status}, separator) + "\n"
	if os.MkdirAll(filepath.Dir(l.Path), dirMode) != nil {
		return
	}
	f, err := os.OpenFile(l.Path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, fileMode)
	if err != nil {
		return
	}
	_, _ = f.WriteString(line)
	_ = f.Close()
}

// clean keeps a name from breaking the line format.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' || r == '\r' {
			return ' '
		}
		return r
	}, s)
}
