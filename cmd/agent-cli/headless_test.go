package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/llmtest"
)

// Headless run still takes its prompt from the arguments and never writes the terminal progress sequence.
func TestHeadlessRunWritesNoProgressSequence(t *testing.T) {
	_, cwd := chatEnv(t, llmtest.TextReply("done"))
	var stdout, stderr bytes.Buffer
	if code := run([]string{cmdRun, "--cwd", cwd, "hello"}, nil, &stdout, &stderr); code != exitOK {
		t.Fatalf("run: %d %s", code, stderr.String())
	}
	if out := stdout.String() + stderr.String(); !strings.Contains(out, "done") || strings.Contains(out, "\x1b]9;4") {
		t.Fatalf("stdout %q stderr %q", stdout.String(), stderr.String())
	}
}
