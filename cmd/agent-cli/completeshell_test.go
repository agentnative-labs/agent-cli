package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// fakeAgentCLI is a stand-in for the binary that answers __complete with fixed lines
// and logs its arguments, so the scripts are tested without the real one.
const fakeAgentCLI = `#!/bin/sh
echo "$*" >> "$FAKE_LOG"
[ "$1" = __complete ] || exit 1
case "$2" in
  agents) printf 'default\tGeneral agent\nreviewer\treviews code\n' ;;
  models) printf 'fast\talpha/x\nalpha/\tprovider\n' ;;
  profiles) printf 'a:b\tcolon name\n' ;;
  signin-providers) printf 'chatgpt\tChatGPT\n' ;;
  sessions) printf 'aaaa-1\t2026-01-01 first\n' ;;
esac
`

type shellEnv struct {
	dir, bin, log string
	env           []string
}

// newShellEnv writes the fake binary into a temporary PATH directory; HOME and ZDOTDIR are
// temporary too, so no user startup file or completion cache is read.
func newShellEnv(t *testing.T) shellEnv {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "agent-cli"), []byte(fakeAgentCLI), 0o755); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(dir, "calls.log")
	return shellEnv{dir: dir, bin: bin, log: log, env: []string{
		"PATH=" + bin + ":/usr/bin:/bin", "HOME=" + dir, "ZDOTDIR=" + dir, "FAKE_LOG=" + log,
	}}
}

func (e shellEnv) calls() string {
	data, _ := os.ReadFile(e.log)
	return string(data)
}

func (e shellEnv) run(t *testing.T, shell string, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	cmd := exec.Command(shell, args...)
	cmd.Env = e.env
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err = cmd.Run()
	return out.String(), errOut.String(), err
}

func lookShell(t *testing.T, name string) string {
	t.Helper()
	path, err := exec.LookPath(name)
	if err != nil {
		t.Skipf("%s not installed", name)
	}
	return path
}

// bashComplete sources the script, sets the completion variables and returns COMPREPLY.
func (e shellEnv) bashComplete(t *testing.T, script string, cword int, words ...string) []string {
	t.Helper()
	const body = `source "$0"; cword=$1; shift; COMP_WORDS=("$@"); COMP_CWORD=$cword
_agent_cli_complete
if [ ${#COMPREPLY[@]} -gt 0 ]; then printf '%s\n' "${COMPREPLY[@]}"; fi`
	out, errOut, err := e.run(t, "/bin/bash", append([]string{"-c", body, script, strconv.Itoa(cword)}, words...)...)
	if err != nil || errOut != "" {
		t.Fatalf("%q: %v %q", words, err, errOut)
	}
	if out == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(out, "\n"), "\n")
}

func TestBashCompletionBehaviour(t *testing.T) {
	lookShell(t, "/bin/bash")
	e := newShellEnv(t)
	script := writeScript(t, shellBash)
	proj := filepath.Join(e.dir, "proj")
	if err := os.Mkdir(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name  string
		cword int
		words []string
		want  []string
	}{
		{"first word", 1, []string{"agent-cli", ""}, strings.Fields(commandNames())},
		{"first word prefix", 1, []string{"agent-cli", "se"}, []string{"sessions"}},
		{"chat flags", 1, []string{"agent-cli", "--c"}, []string{"--cwd", "--continue"}},
		{"after agent flag", 2, []string{"agent-cli", "--agent", ""}, []string{"default", "reviewer"}},
		{"single dash form", 2, []string{"agent-cli", "-agent", "rev"}, []string{"reviewer"}},
		{"run model", 3, []string{"agent-cli", "run", "--model", ""}, []string{"fast", "alpha/"}},
		{"sessions dash", 2, []string{"agent-cli", "sessions", "-"}, []string{"--all", "--cwd"}},
		{"resume", 2, []string{"agent-cli", "--resume", ""}, []string{"aaaa-1"}},
		{"login", 2, []string{"agent-cli", "login", ""}, []string{"chatgpt"}},
		{"login argument taken", 3, []string{"agent-cli", "login", "chatgpt", ""}, nil},
		{"profile", 2, []string{"agent-cli", "profile", ""}, []string{"a:b"}},
		{"completion", 2, []string{"agent-cli", "completion", ""}, shellNames},
		{"directory", 2, []string{"agent-cli", "--cwd", proj[:len(proj)-2]}, []string{proj}},
		{"after terminator", 3, []string{"agent-cli", "--", "-"}, nil},
		{"unknown command", 2, []string{"agent-cli", "nope", ""}, nil},
		{"outside PATH", 2, []string{filepath.Join(e.bin, "agent-cli"), "--agent", ""}, []string{"default", "reviewer"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := e.bashComplete(t, script, tc.cword, tc.words...)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
	t.Run("cwd is passed on", func(t *testing.T) {
		e.bashComplete(t, script, 4, "agent-cli", "--cwd", "~/work", "--resume", "")
		if want := "__complete sessions --cwd " + e.dir + "/work\n"; !strings.Contains(e.calls(), want) {
			t.Fatalf("calls %q lack %q", e.calls(), want)
		}
	})
}

func TestBashCompletionSurvivesExpansionCharacters(t *testing.T) {
	lookShell(t, "/bin/bash")
	e := newShellEnv(t)
	marker := filepath.Join(e.dir, "ran")
	hostile := "#!/bin/sh\nprintf '$(touch " + marker + ")\\n'\n"
	if err := os.WriteFile(filepath.Join(e.bin, "agent-cli"), []byte(hostile), 0o755); err != nil {
		t.Fatal(err)
	}
	got := e.bashComplete(t, writeScript(t, shellBash), 2, "agent-cli", "--agent", "")
	if _, err := os.Stat(marker); err == nil || len(got) != 1 {
		t.Fatalf("a candidate was expanded: %q", got)
	}
}

func TestZshCompletionLoads(t *testing.T) {
	zsh := lookShell(t, "zsh")
	e := newShellEnv(t)
	script := writeScript(t, shellZsh)
	out, errOut, err := e.run(t, zsh, "-f", "-c", `source "$0"`, script)
	if err != nil || out != "" || errOut != "" {
		t.Fatalf("source without compinit: %v stdout %q stderr %q", err, out, errOut)
	}
	const body = `autoload -U compinit; compinit -u -d "$1"; source "$0"; whence -w _agent_cli; print -r -- ${_comps[agent-cli]}`
	out, errOut, err = e.run(t, zsh, "-f", "-c", body, script, filepath.Join(e.dir, "zcompdump"))
	if err != nil || errOut != "" || !strings.Contains(out, "_agent_cli: function") || !strings.HasSuffix(out, "_agent_cli\n") {
		t.Fatalf("after compinit: %v stdout %q stderr %q", err, out, errOut)
	}
}

// zshComplete runs _agent_cli with stubs for the completion builtins: _describe prints the
// items of its array argument after its options and logs its arguments, _files prints its arguments.
func (e shellEnv) zshComplete(t *testing.T, script string, current int, words ...string) []string {
	t.Helper()
	var quoted []string
	for _, w := range words {
		quoted = append(quoted, shellQuote(w))
	}
	body := fmt.Sprintf(`source "$0"
_describe() { print -r -- "describe $*" >> "$FAKE_LOG"; while [[ $1 == -* ]]; do [[ $1 == -t ]] && shift; shift; done; print -rl -- "${(@P)2}"; }
_files() { print -r -- "files $*"; }
words=(%s); CURRENT=%d
_agent_cli`, strings.Join(quoted, " "), current)
	out, errOut, err := e.run(t, "zsh", "-f", "-c", body, script)
	if err != nil || errOut != "" {
		t.Fatalf("%q: %v %q", words, err, errOut)
	}
	if out == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(out, "\n"), "\n")
}

func TestZshCompletionBehaviour(t *testing.T) {
	lookShell(t, "zsh")
	e := newShellEnv(t)
	script := writeScript(t, shellZsh)
	cases := []struct {
		name    string
		current int
		words   []string
		want    []string
		// listed only checks that something is offered; the "lists" subtest checks what.
		listed bool
	}{
		{"first word", 2, []string{"agent-cli", ""}, nil, true},
		{"after agent flag", 3, []string{"agent-cli", "--agent", ""}, []string{"default:General agent", "reviewer:reviews code"}, false},
		{"single dash form", 3, []string{"agent-cli", "-agent", ""}, []string{"default:General agent", "reviewer:reviews code"}, false},
		{"sessions dash", 3, []string{"agent-cli", "sessions", "-"}, nil, true},
		{"login", 3, []string{"agent-cli", "login", ""}, []string{"chatgpt:ChatGPT"}, false},
		{"login argument taken", 4, []string{"agent-cli", "login", "chatgpt", ""}, nil, false},
		{"colon in a name", 3, []string{"agent-cli", "profile", ""}, []string{`a\:b:colon name`}, false},
		{"model prefix", 4, []string{"agent-cli", "run", "--model", ""}, []string{"fast:alpha/x", "alpha/:provider"}, false},
		{"directory", 3, []string{"agent-cli", "--cwd", ""}, []string{"files -/"}, false},
		{"after terminator", 4, []string{"agent-cli", "--", "x", "-"}, nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := e.zshComplete(t, script, tc.current, tc.words...)
			if tc.want == nil && tc.listed {
				if len(got) == 0 {
					t.Fatal("no items")
				}
				return
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
	t.Run("lists", func(t *testing.T) {
		commands := strings.Join(e.zshComplete(t, script, 2, "agent-cli", ""), "\n")
		flags := strings.Join(e.zshComplete(t, script, 3, "agent-cli", "sessions", "-"), "\n")
		for _, want := range []string{"sessions:list stored sessions", "completion:print a shell completion script"} {
			if !strings.Contains(commands, want) {
				t.Errorf("commands lack %q", want)
			}
		}
		if strings.Contains(commands, cmdComplete) || !strings.Contains(flags, "--all:") || !strings.Contains(flags, "--cwd:") {
			t.Errorf("flags %q commands %q", flags, commands)
		}
	})
}
