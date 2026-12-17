package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const emDash = "\u2014"

func TestCompletionScriptsContainTheTable(t *testing.T) {
	exe, _ := os.Executable()
	for _, shell := range shellNames {
		script, ok := completionScript(shell)
		if !ok {
			t.Fatalf("no script for %s", shell)
		}
		if strings.Contains(script, "@@") || strings.Contains(script, emDash) || (exe != "" && strings.Contains(script, exe)) {
			t.Errorf("%s: placeholder left over, em dash or absolute path in the script", shell)
		}
		for _, spec := range allSpecs() {
			if spec.name != cmdChat && !strings.Contains(script, spec.name) {
				t.Errorf("%s: lacks command %s", shell, spec.name)
			}
			for _, f := range spec.flags {
				if !strings.Contains(script, flagWord(f.name)) {
					t.Errorf("%s: %s lacks flag %s", shell, spec.name, flagWord(f.name))
				}
			}
		}
		if !strings.Contains(script, cmdComplete+" ") {
			t.Errorf("%s: no call of the hidden command", shell)
		}
		registration := map[string]string{shellBash: "complete -F _agent_cli_complete agent-cli\n", shellZsh: "compdef _agent_cli agent-cli\n"}[shell]
		if !strings.Contains(script, registration) {
			t.Errorf("%s: registration %q missing", shell, registration)
		}
	}
}

func TestFlagWordFollowsUsage(t *testing.T) {
	if flagWord(flagAgent) != "--agent" || flagWord(flagContinueShort) != "-c" {
		t.Fatalf("%q %q", flagWord(flagAgent), flagWord(flagContinueShort))
	}
	if !strings.Contains(usage, flagWord(flagAgent)) || !strings.Contains(usage, flagWord(flagSessionID)) {
		t.Fatal("usage does not show the double dash form")
	}
}

func TestCompletionCommand(t *testing.T) {
	for _, shell := range shellNames {
		var stdout, stderr bytes.Buffer
		if code := run([]string{cmdCompletion, shell}, nil, &stdout, &stderr); code != exitOK || stdout.Len() == 0 || stderr.Len() != 0 {
			t.Errorf("%s: exit %d, %d bytes, stderr %q", shell, code, stdout.Len(), stderr.String())
		}
	}
	for _, args := range [][]string{{cmdCompletion}, {cmdCompletion, "fish"}, {cmdCompletion, shellZsh, shellBash}} {
		var stdout, stderr bytes.Buffer
		code := run(args, nil, &stdout, &stderr)
		if code != exitUsage || stdout.Len() != 0 || !strings.Contains(stderr.String(), "zsh or bash") {
			t.Errorf("%v: exit %d stdout %q stderr %q", args, code, stdout.String(), stderr.String())
		}
	}
}

// writeScript saves the generated script of shell in a temporary directory.
func writeScript(t *testing.T, shell string) string {
	t.Helper()
	script, _ := completionScript(shell)
	path := filepath.Join(t.TempDir(), "agent-cli."+shell)
	if err := os.WriteFile(path, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCompletionScriptSyntax(t *testing.T) {
	for shell, bin := range map[string]string{shellBash: "/bin/bash", shellZsh: "zsh"} {
		t.Run(shell, func(t *testing.T) {
			path, err := exec.LookPath(bin)
			if err != nil {
				t.Skipf("%s not installed", shell)
			}
			if out, err := exec.Command(path, "-n", writeScript(t, shell)).CombinedOutput(); err != nil {
				t.Errorf("%s -n: %v\n%s", shell, err, out)
			}
		})
	}
}
