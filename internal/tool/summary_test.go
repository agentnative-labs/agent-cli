package tool

import (
	"encoding/json"
	"testing"
)

func TestSummary(t *testing.T) {
	const maxLen = 40
	for _, tc := range []struct{ name, tool, args, want string }{
		{"command", BashName, `{"command":"ls -la\nmore"}`, "ls -la ..."},
		{"path", ReadName, `{"path":"a.txt"}`, "a.txt"},
		{"agent first prompt line", AgentName, `{"agent":"explorer","prompt":"Repository to inspect\nsecond line"}`, "explorer: Repository to inspect"},
		{"agent with model", AgentName, `{"agent":"explorer","prompt":"scan","model":"fast"}`, "explorer (fast): scan"},
		{"agent truncated", AgentName, `{"agent":"explorer","prompt":"0123456789012345678901234567890123456789"}`, "explorer: 012345678901234567890123456789..."},
		{"agent unparseable", AgentName, `{"agent":`, `{"agent":`},
		{"agent without name", AgentName, `{"prompt":"x"}`, `{"prompt":"x"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Summary(tc.tool, json.RawMessage(tc.args), maxLen); got != tc.want {
				t.Fatalf("Summary = %q, want %q", got, tc.want)
			}
		})
	}
}
