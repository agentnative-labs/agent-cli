package tui

import (
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/agent"
)

func TestToolActivityWording(t *testing.T) {
	for _, tc := range []struct{ name, tool, summary, want string }{
		{"read", "read", "x.go", "Reading x.go"},
		{"read with directories", "read", "internal/auth/handler.go", "Reading handler.go"},
		{"write", "write", "/tmp/out/notes.md", "Writing notes.md"},
		{"edit", "edit", "a/b/c.go", "Editing c.go"},
		{"image", "image", "art/logo.png", "Generating logo.png"},
		{"bash", "bash", "go test ./...", "Running go test ./..."},
		{"outline", "outline", "internal/tool/read.go", "Outlining read.go"},
		{"webfetch", "webfetch", "https://go.dev/doc/", "Fetching https://go.dev/doc/"},
		{"agent", "agent", "explorer: map the auth flow", "Delegating to explorer: map the auth flow"},
		{"unknown tool", "lint", "main.go", "lint: main.go"},
		{"no summary", "lint", "", "lint"},
		{"file tool without a path", "read", "", "read"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := toolActivity(tc.tool, tc.summary); got != tc.want {
				t.Fatalf("toolActivity(%q, %q) = %q, want %q", tc.tool, tc.summary, got, tc.want)
			}
		})
	}
}

func TestPhaseWording(t *testing.T) {
	s := newScript(t)
	for _, step := range []struct {
		kind agent.EventKind
		want string
	}{
		{agent.EventWaiting, "waiting for model"},
		{agent.EventReasoningDelta, "thinking"},
		{agent.EventStreamingStarted, "responding"},
	} {
		s.emit(runA, step.kind)
		if got := rowTexts(s.r, s.clock.Now(), 0)[0]; got != "○ explorer  "+step.want+"  0.0s  0s · 0" {
			t.Errorf("%s: %q", step.kind, got)
		}
	}
}
