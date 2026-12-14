package claudecode

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

const liveEnv = "AGENT_CLI_LIVE_CLAUDE"

// TestLiveClaude runs the real claude binary with the owner's login; it is skipped
// unless AGENT_CLI_LIVE_CLAUDE=1.
func TestLiveClaude(t *testing.T) {
	if os.Getenv(liveEnv) != "1" {
		t.Skipf("set %s=1 to run against the installed claude binary", liveEnv)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	var c collector
	text, _, err := Run(ctx, Params{
		Command:            "claude",
		AppendSystemPrompt: true,
		SystemPrompt:       "Answer with exactly one word.",
		Prompt:             "Reply with the single word: pong",
		Model:              "haiku",
		MaxTurns:           2,
		Cwd:                t.TempDir(),
		Call:               echoTool,
	}, c.sink)
	if err != nil || !strings.Contains(strings.ToLower(text), "pong") {
		t.Fatalf("%q %v", text, err)
	}
	if c.count(EventWaiting) != 1 || c.count(EventUsage) != 1 {
		t.Fatalf("waiting %d usage %d", c.count(EventWaiting), c.count(EventUsage))
	}
}
