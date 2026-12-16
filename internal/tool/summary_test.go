package tool

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSummary(t *testing.T) {
	long := strings.Repeat("x", summaryMaxLen+20)
	for _, tc := range []struct{ name, tool, args, want string }{
		{"command", BashName, `{"command":"ls -la\nmore"}`, "ls -la ..."},
		{"path", ReadName, `{"path":"a.txt"}`, "a.txt"},
		{"url", WebFetchName, `{"url":"https://go.dev/doc","render":true}`, "https://go.dev/doc"},
		{"url password redacted", WebFetchName, `{"url":"https://user:pw@go.dev/doc"}`, "https://user:xxxxx@go.dev/doc"},
		{"url unparseable redacted", WebFetchName, `{"url":"https://user:pw@go.dev`, `{"url":"https://user:xxxxx@go.dev`},
		{"url user without password", WebFetchName, `{"url":"https://user@go.dev/"}`, "https://user@go.dev/"},
		{"agent first prompt line", AgentName, `{"agent":"explorer","prompt":"Repository to inspect\nsecond line"}`, "explorer: Repository to inspect"},
		{"agent with model", AgentName, `{"agent":"explorer","prompt":"scan","model":"fast"}`, "explorer (fast): scan"},
		{"agent with description", AgentName, `{"agent":"explorer","prompt":"long prompt text","description":"map the auth flow"}`, "explorer: map the auth flow"},
		{"agent with description and model", AgentName, `{"agent":"explorer","prompt":"x","model":"fast","description":"map the auth flow"}`, "explorer (fast): map the auth flow"},
		{"agent multi-line description", AgentName, `{"agent":"explorer","prompt":"x","description":"one\ntwo"}`, "explorer: one"},
		{"truncated", BashName, `{"command":"` + long + `"}`, long[:summaryMaxLen] + "..."},
		{"agent unparseable", AgentName, `{"agent":`, `{"agent":`},
		{"agent without name", AgentName, `{"prompt":"x"}`, `{"prompt":"x"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Summary(tc.tool, json.RawMessage(tc.args)); got != tc.want {
				t.Fatalf("Summary = %q, want %q", got, tc.want)
			}
		})
	}
}
