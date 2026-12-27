package guard

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeGuard writes an executable script that records its stdin and arguments, then runs body.
func fakeGuard(t *testing.T, body string) (Guard, string) {
	t.Helper()
	dir := t.TempDir()
	record := filepath.Join(dir, "stdin.json")
	script := filepath.Join(dir, "guard")
	content := "#!/bin/sh\ncat > " + record + "\necho \"$@\" > " + record + ".args\n" + body + "\n"
	if err := os.WriteFile(script, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
	return Guard{Command: script, Timeout: 2 * time.Second}, record
}

func TestAllowAndPayload(t *testing.T) {
	g, record := fakeGuard(t, "exit 0")
	cmd := "echo 'a b' \"c\"\nls"
	d := g.Check(context.Background(), "default", "/tmp/project", cmd)
	if !d.Allowed {
		t.Fatalf("blocked: %s", d.Reason)
	}
	data, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]string
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"command": cmd, "cwd": "/tmp/project", "agent": "default"}
	if len(got) != len(want) || got["command"] != want["command"] || got["cwd"] != want["cwd"] || got["agent"] != want["agent"] {
		t.Fatalf("payload %v", got)
	}
	args, _ := os.ReadFile(record + ".args")
	if strings.TrimSpace(string(args)) != "hook generic" {
		t.Fatalf("args %q", args)
	}
}

func TestBlocks(t *testing.T) {
	cases := []struct {
		name, body, want string
		timeout          time.Duration
	}{
		{"block with reason", "echo 'agent-guard: blocked for agent default' >&2; exit 2", "agent-guard: blocked for agent default", 0},
		{"unexpected exit code", "exit 3", "exited with code 3", 0},
		{"timeout", "sleep 5", "timed out", 200 * time.Millisecond},
		{"signal", "kill -9 $$", "guard failed", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g, _ := fakeGuard(t, tc.body)
			if tc.timeout > 0 {
				g.Timeout = tc.timeout
			}
			start := time.Now()
			d := g.Check(context.Background(), "default", t.TempDir(), "ls")
			if d.Allowed || !strings.Contains(d.Reason, tc.want) {
				t.Fatalf("decision %+v, want block containing %q", d, tc.want)
			}
			if time.Since(start) > 3*time.Second {
				t.Fatalf("took %s", time.Since(start))
			}
		})
	}
}

func TestMissingBinary(t *testing.T) {
	g := Guard{Command: filepath.Join(t.TempDir(), "no-such-guard"), Timeout: time.Second}
	d := g.Check(context.Background(), "default", "/", "ls")
	if d.Allowed || !strings.Contains(d.Reason, "not found") || !strings.HasSuffix(d.Reason, InstallURL) {
		t.Fatalf("decision %+v", d)
	}
	g.Command = "agent-cli-no-such-guard-on-path"
	if d := g.Check(context.Background(), "default", "/", "ls"); d.Allowed || !strings.Contains(d.Reason, "not found") {
		t.Fatalf("decision %+v", d)
	}
}

func TestRejectedBeforeGuard(t *testing.T) {
	g, record := fakeGuard(t, "exit 0")
	for _, tc := range []struct{ agent, command string }{
		{"default", "echo \xff\xfe"},
		{"-bad", "ls"},
	} {
		if d := g.Check(context.Background(), tc.agent, "/", tc.command); d.Allowed {
			t.Fatalf("allowed %q as %q", tc.command, tc.agent)
		}
	}
	if _, err := os.Stat(record); !os.IsNotExist(err) {
		t.Fatal("guard was invoked")
	}
}
