package main

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// fakeModelCLI answers `__complete models` with cached ids that contain the awkward characters.
const fakeModelCLI = `#!/bin/sh
echo "$*" >> "$FAKE_LOG"
printf 'fast\tprov/gpt-5\n'
printf 'prov/gpt-5\tGPT 5, 8 ctx\nprov/gpt-6\nprov/z-ai/glm-5.3:free\nprov/z-ai/glm-5.3:paid\n'
printf 'prov/~openai/gpt-sol-latest\tSol latest\nother/\tprovider\n'
`

func modelShellEnv(t *testing.T) shellEnv {
	t.Helper()
	e := newShellEnv(t)
	if err := os.WriteFile(filepath.Join(e.bin, "agent-cli"), []byte(fakeModelCLI), 0o755); err != nil {
		t.Fatal(err)
	}
	return e
}

// bashCompleteLine is bashComplete with COMP_LINE, which bash sets and the script needs to join
// the words it split at a colon; wordbreaks replaces COMP_WORDBREAKS when not empty.
func (e shellEnv) bashCompleteLine(t *testing.T, script, line, wordbreaks string, cword int, words ...string) []string {
	t.Helper()
	const body = `source "$0"; COMP_LINE=$1; if [ -n "$2" ]; then COMP_WORDBREAKS=$2; fi; cword=$3; shift 3; COMP_WORDS=("$@"); COMP_CWORD=$cword
_agent_cli_complete
if [ ${#COMPREPLY[@]} -gt 0 ]; then printf '%s\n' "${COMPREPLY[@]}"; fi`
	out, errOut, err := e.run(t, "/bin/bash", append([]string{"-c", body, script, line, wordbreaks, strconv.Itoa(cword)}, words...)...)
	if err != nil || errOut != "" {
		t.Fatalf("%q: %v %q", words, err, errOut)
	}
	if out == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(out, "\n"), "\n")
}

func TestBashCompletesCachedModelIDs(t *testing.T) {
	lookShell(t, "/bin/bash")
	e := modelShellEnv(t)
	script := writeScript(t, shellBash)
	const base = "agent-cli run --model "
	cases := []struct {
		name  string
		line  string
		cword int
		words []string
		want  []string
	}{
		{"prefix", base + "prov/gp", 3, []string{"agent-cli", "run", "--model", "prov/gp"}, []string{"prov/gpt-5", "prov/gpt-6"}},
		{"after a colon", base + "prov/z-ai/glm-5.3:", 4, []string{"agent-cli", "run", "--model", "prov/z-ai/glm-5.3", ":"}, []string{"free", "paid"}},
		{"typed after a colon", base + "prov/z-ai/glm-5.3:fr", 5, []string{"agent-cli", "run", "--model", "prov/z-ai/glm-5.3", ":", "fr"}, []string{"free"}},
		{"word not split", base + "prov/z-ai/glm-5.3:pa", 3, []string{"agent-cli", "run", "--model", "prov/z-ai/glm-5.3:pa"}, []string{"paid"}},
		{"tilde stays literal", base + "prov/~op", 3, []string{"agent-cli", "run", "--model", "prov/~op"}, []string{"prov/~openai/gpt-sol-latest"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := e.bashCompleteLine(t, script, tc.line, "", tc.cword, tc.words...)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
	t.Run("colon is no word break", func(t *testing.T) {
		got := e.bashCompleteLine(t, script, base+"prov/z-ai/glm-5.3:pa", " ", 3, "agent-cli", "run", "--model", "prov/z-ai/glm-5.3:pa")
		if want := []string{"prov/z-ai/glm-5.3:paid"}; !slices.Equal(got, want) {
			t.Fatalf("got %q, want %q", got, want)
		}
	})
	t.Run("one call of the binary", func(t *testing.T) {
		before := strings.Count(e.calls(), "\n")
		e.bashCompleteLine(t, script, base+"prov/", "", 3, "agent-cli", "run", "--model", "prov/")
		if n := strings.Count(e.calls(), "\n") - before; n != 1 {
			t.Fatalf("%d calls", n)
		}
	})
}

func TestBashWordJoinKeepsOtherCompletionsWorking(t *testing.T) {
	lookShell(t, "/bin/bash")
	e := modelShellEnv(t)
	script := writeScript(t, shellBash)
	t.Run("flags after a colon word", func(t *testing.T) {
		got := e.bashCompleteLine(t, script, "agent-cli run --model a:b --mo", "", 6, "agent-cli", "run", "--model", "a", ":", "b", "--mo")
		if want := []string{"--model"}; !slices.Equal(got, want) {
			t.Fatalf("got %q, want %q", got, want)
		}
	})
	t.Run("cursor before a colon word", func(t *testing.T) {
		got := e.bashCompleteLine(t, script, "agent-cli run --mo x:y", "", 2, "agent-cli", "run", "--mo", "x", ":", "y")
		if want := []string{"--model"}; !slices.Equal(got, want) {
			t.Fatalf("got %q, want %q", got, want)
		}
	})
	t.Run("cwd and profile values with a colon", func(t *testing.T) {
		line := "agent-cli run --cwd /a:b --profile p:q --model prov/gp"
		e.bashCompleteLine(t, script, line, "", 11, "agent-cli", "run", "--cwd", "/a", ":", "b", "--profile", "p", ":", "q", "--model", "prov/gp")
		if got := e.calls(); !strings.Contains(got, "--cwd /a:b") || !strings.Contains(got, "--profile p:q") {
			t.Fatalf("calls %q", got)
		}
	})
	t.Run("a word that is not in the line", func(t *testing.T) {
		got := e.bashCompleteLine(t, script, "agent-cli run --mo x:y", "", 2, "agent-cli", "run", "--mo", "zz", ":", "y")
		if want := []string{"--model"}; !slices.Equal(got, want) {
			t.Fatalf("got %q, want %q", got, want)
		}
	})
}

func TestZshOffersCachedModelIDsIntact(t *testing.T) {
	lookShell(t, "zsh")
	e := modelShellEnv(t)
	got := e.zshComplete(t, writeScript(t, shellZsh), 4, "agent-cli", "run", "--model", "prov/gp")
	want := []string{
		"fast:prov/gpt-5", "prov/gpt-5:GPT 5, 8 ctx", "prov/gpt-6", `prov/z-ai/glm-5.3\:free`, `prov/z-ai/glm-5.3\:paid`,
		"prov/~openai/gpt-sol-latest:Sol latest", "other/:provider",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}
