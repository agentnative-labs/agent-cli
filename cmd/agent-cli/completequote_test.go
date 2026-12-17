package main

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const (
	bashShell       = "/bin/bash"
	bashLegacyMajor = 4
	spacedDir       = "my dir"
)

func bashMajor(t *testing.T, e shellEnv) int {
	t.Helper()
	out, _, err := e.run(t, bashShell, "-c", `echo ${BASH_VERSINFO[0]}`)
	n, convErr := strconv.Atoi(strings.TrimSpace(out))
	if err != nil || convErr != nil {
		t.Fatalf("bash version %q: %v %v", out, err, convErr)
	}
	return n
}

// TestBashLoadForms shows why bash uses eval: on bash before 4, source <(...) reads nothing.
func TestBashLoadForms(t *testing.T) {
	lookShell(t, bashShell)
	e := newShellEnv(t)
	script := writeScript(t, shellBash)
	const probe = `; type -t _agent_cli_complete`
	out, errOut, err := e.run(t, bashShell, "-c", `eval "$(cat "$0")"`+probe, script)
	if err != nil || errOut != "" || strings.TrimSpace(out) != "function" {
		t.Fatalf("eval form: %v stdout %q stderr %q", err, out, errOut)
	}
	if bashMajor(t, e) >= bashLegacyMajor {
		t.Skip("source <(...) works on this bash")
	}
	out, _, _ = e.run(t, bashShell, "-c", `source <(cat "$0")`+probe, script)
	if strings.TrimSpace(out) != "" {
		t.Fatalf("source <(...) defined the function (%q); docs may use it again", out)
	}
}

func TestZshLoadsThroughProcessSubstitution(t *testing.T) {
	zsh := lookShell(t, "zsh")
	e := newShellEnv(t)
	out, errOut, err := e.run(t, zsh, "-f", "-c", `source <(cat "$0"); whence -w _agent_cli`, writeScript(t, shellZsh))
	if err != nil || errOut != "" || !strings.Contains(out, "_agent_cli: function") {
		t.Fatalf("%v stdout %q stderr %q", err, out, errOut)
	}
}

func TestBashDirectoryCandidatesAreEscaped(t *testing.T) {
	lookShell(t, bashShell)
	e := newShellEnv(t)
	if bashMajor(t, e) >= bashLegacyMajor {
		t.Skip("compopt is available, the shell escapes file names")
	}
	root := filepath.Join(e.dir, "dirs") + "/"
	for _, name := range []string{"sp ace", "$(touch pwned)", "[ab]", "a"} {
		if err := os.MkdirAll(root+name, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	got := e.bashComplete(t, writeScript(t, shellBash), 2, "agent-cli", "--cwd", root)
	want := []string{root + `sp\ ace`, root + `\$\(touch\ pwned\)`, root + `\[ab\]`, root + "a"}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	if _, err := os.Stat("pwned"); err == nil {
		t.Fatal("a directory name was executed")
	}
}

func TestBashCommandLineWordsAreUnquoted(t *testing.T) {
	lookShell(t, bashShell)
	script := writeScript(t, shellBash)
	cases := []struct{ name, word, bin, want string }{
		{"double quoted", `"` + spacedDir + `"`, "agent-cli", "--cwd " + spacedDir},
		{"single quoted", `'` + spacedDir + `'`, "agent-cli", "--cwd " + spacedDir},
		{"backslash", `my\ dir`, "agent-cli", "--cwd " + spacedDir},
		{"tilde", `~/work`, "agent-cli", "--cwd {dir}/work"},
		{"tilde command word", `x`, "~/bin/agent-cli", "--cwd x"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newShellEnv(t)
			e.bashComplete(t, script, 4, tc.bin, "--cwd", tc.word, "--resume", "")
			want := "__complete sessions " + strings.ReplaceAll(tc.want, "{dir}", e.dir) + "\n"
			if !strings.Contains(e.calls(), want) {
				t.Fatalf("calls %q lack %q", e.calls(), want)
			}
		})
	}
}

func TestBashPassesProfileOn(t *testing.T) {
	lookShell(t, bashShell)
	e := newShellEnv(t)
	e.bashComplete(t, writeScript(t, shellBash), 4, "agent-cli", "--profile", "gateway", "--model", "")
	if want := "__complete models --profile gateway\n"; !strings.Contains(e.calls(), want) {
		t.Fatalf("calls %q lack %q", e.calls(), want)
	}
}

func TestBashCallsTheBinaryNotAFunction(t *testing.T) {
	lookShell(t, bashShell)
	e := newShellEnv(t)
	const body = `source "$0"; agent-cli() { echo shadowed >> "$FAKE_LOG"; }
COMP_WORDS=(agent-cli --agent ""); COMP_CWORD=2; _agent_cli_complete; printf '%s\n' "${COMPREPLY[@]}"`
	out, errOut, err := e.run(t, bashShell, "-c", body, writeScript(t, shellBash))
	if err != nil || errOut != "" || !strings.Contains(out, "reviewer") || strings.Contains(e.calls(), "shadowed") {
		t.Fatalf("%v stdout %q stderr %q calls %q", err, out, errOut, e.calls())
	}
}

func TestZshCommandLineWordsAreUnquoted(t *testing.T) {
	lookShell(t, "zsh")
	script := writeScript(t, shellZsh)
	cases := []struct{ name, bin, word, want string }{
		{"double quoted", "agent-cli", `"` + spacedDir + `"`, "--cwd " + spacedDir},
		{"backslash", "agent-cli", `my\ dir`, "--cwd " + spacedDir},
		{"tilde", "agent-cli", `~/work`, "--cwd {dir}/work"},
		{"tilde command word", "~/bin/agent-cli", "x", "--cwd x"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newShellEnv(t)
			e.zshComplete(t, script, 5, tc.bin, "--cwd", tc.word, "--resume", "")
			want := "__complete sessions " + strings.ReplaceAll(tc.want, "{dir}", e.dir) + "\n"
			if !strings.Contains(e.calls(), want) {
				t.Fatalf("calls %q lack %q", e.calls(), want)
			}
		})
	}
}

func TestZshPassesProfileOnAndKeepsSessionOrder(t *testing.T) {
	lookShell(t, "zsh")
	e := newShellEnv(t)
	script := writeScript(t, shellZsh)
	e.zshComplete(t, script, 5, "agent-cli", "--profile", "gateway", "--model", "")
	if want := "__complete models --profile gateway\n"; !strings.Contains(e.calls(), want) {
		t.Fatalf("calls %q lack %q", e.calls(), want)
	}
	e.zshComplete(t, script, 3, "agent-cli", "--resume", "")
	if want := "describe -V -t sessions sessions"; !strings.Contains(e.calls(), want) {
		t.Fatalf("calls %q lack %q", e.calls(), want)
	}
	e.zshComplete(t, script, 3, "agent-cli", "--agent", "")
	if strings.Contains(e.calls(), "describe -V -t agents") {
		t.Fatalf("agents must stay sorted: %q", e.calls())
	}
}
