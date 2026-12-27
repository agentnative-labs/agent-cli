package main

import (
	"os"
	"path/filepath"
	"testing"
)

// Homebrew installs the script as fpath/_agent-cli, so the first Tab runs the file as that function.
func TestZshCompletionAutoloaded(t *testing.T) {
	zsh := lookShell(t, "zsh")
	e := newShellEnv(t)
	fpath := filepath.Join(e.dir, "fpath")
	if err := os.Mkdir(fpath, 0o755); err != nil {
		t.Fatal(err)
	}
	script, _ := completionScript(shellZsh)
	if err := os.WriteFile(filepath.Join(fpath, "_agent-cli"), []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	const body = `fpath=("$1" $fpath); autoload -Uz compinit; compinit -u -d "$2"
_describe() { while [[ $1 == -* ]]; do [[ $1 == -t ]] && shift; shift; done; print -rl -- "${(@P)2}"; }
words=(agent-cli --agent ''); CURRENT=3
${_comps[agent-cli]}
${_comps[agent-cli]}`
	out, errOut, err := e.run(t, zsh, "-f", "-c", body, "zsh", fpath, filepath.Join(e.dir, "zcompdump"))
	const agents = "default:General agent\nreviewer:reviews code\n"
	if err != nil || errOut != "" || out != agents+agents {
		t.Fatalf("%v stdout %q stderr %q", err, out, errOut)
	}
}
