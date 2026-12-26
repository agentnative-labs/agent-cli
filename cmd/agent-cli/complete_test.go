package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/agentnative-labs/agent-cli/internal/config"
	"github.com/agentnative-labs/agent-cli/internal/session"
	"github.com/agentnative-labs/agent-cli/internal/subscription"
)

const completeConfigYAML = `default_model: fast
providers:
  alpha:
    base_url: http://127.0.0.1:1/v1
  beta:
    type: chatgpt
models:
  fast: alpha/m1
  smart: beta/m2
profile: work
profiles:
  work:
    fast: alpha/x
  home:
    fast: alpha/y
`

// completeEnv points HOME, the config and the state at temporary directories and returns
// a working directory; an empty cfg writes no config file.
func completeEnv(t *testing.T, cfg string) (cwd string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv(config.EnvProfile, "")
	cfgHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	if cfg != "" {
		dir := filepath.Join(cfgHome, "agent-cli")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(cfg), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return t.TempDir()
}

// complete runs the hidden command through run, checks it is quiet and returns its lines.
func complete(t *testing.T, args ...string) []string {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if code := run(append([]string{cmdComplete}, args...), strings.NewReader(""), &stdout, &stderr); code != exitOK || stderr.Len() != 0 {
		t.Fatalf("%v: exit %d, stderr %q", args, code, stderr.String())
	}
	if stdout.Len() == 0 {
		return nil
	}
	return strings.Split(strings.TrimSuffix(stdout.String(), "\n"), "\n")
}

func wantLines(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
}

func TestCompleteConfigKinds(t *testing.T) {
	completeEnv(t, completeConfigYAML)
	wantLines(t, complete(t, string(kindModel)), "fast\talpha/x", "smart\tbeta/m2", "alpha/\tprovider", "beta/\tprovider")
	wantLines(t, complete(t, string(kindProfile)), "home", "work\tactive")
	wantLines(t, complete(t, string(kindProvider)), "alpha\t"+config.ProviderOpenAI, "beta\t"+config.ProviderChatGPT)
	wantLines(t, complete(t, string(kindSignin)), "beta\t"+subscription.ChatGPT.Title)
}

func TestCompleteModelsFollowTheProfileOnTheLine(t *testing.T) {
	completeEnv(t, completeConfigYAML)
	wantLines(t, complete(t, string(kindModel), "--profile", "home"), "fast\talpha/y", "smart\tbeta/m2", "alpha/\tprovider", "beta/\tprovider")
	wantLines(t, complete(t, string(kindModel), "--profile", "nope"), "fast\talpha/x", "smart\tbeta/m2", "alpha/\tprovider", "beta/\tprovider")
}

func TestCompleteModelsUseTheProjectProfileOfCwd(t *testing.T) {
	other := completeEnv(t, completeConfigYAML)
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "repo")
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath, err := config.DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	stateDir, err := config.StateDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := config.SwitchProjectProfile(cfgPath, stateDir, root, "home"); err != nil {
		t.Fatal(err)
	}
	tail := []string{"smart\tbeta/m2", "alpha/\tprovider", "beta/\tprovider"}
	wantLines(t, complete(t, string(kindModel), "--cwd", root), append([]string{"fast\talpha/y"}, tail...)...)
	wantLines(t, complete(t, string(kindProfile), "--cwd", root), "home\tactive", "work")
	wantLines(t, complete(t, string(kindModel), "--cwd", other), append([]string{"fast\talpha/x"}, tail...)...)
}

func TestCompleteAgents(t *testing.T) {
	cwd := completeEnv(t, completeConfigYAML)
	writeAgents(t, cwd, map[string]string{
		"reviewer.md": "---\ndescription: \"reviews\\tcode\\nfast\"\nmodel: fast\ntools: read\n---\nprompt\n",
		"broken.md":   "---\ndescription: bad model\nmodel: nowhere\ntools: read\n---\nprompt\n",
	})
	got := complete(t, string(kindAgent), "--cwd", cwd)
	if len(got) != 2 || !strings.HasPrefix(got[0], "default\t") || got[1] != "reviewer\treviews code fast" {
		t.Fatalf("agents %q", got)
	}
}

func saveSession(t *testing.T, store session.Store, id, cwd, title string, updated time.Time) {
	t.Helper()
	s := session.New(cwd, "default", updated)
	s.ID, s.Title = id, title
	if err := store.Save(s); err != nil {
		t.Fatal(err)
	}
}

func TestCompleteSessions(t *testing.T) {
	cwd := completeEnv(t, completeConfigYAML)
	dir, err := session.DefaultDir()
	if err != nil {
		t.Fatal(err)
	}
	store, canon := session.Store{Dir: dir}, session.CanonicalDir(cwd)
	t0 := time.Date(2026, 3, 4, 5, 6, 0, 0, time.UTC)
	saveSession(t, store, "old", canon, "first", t0)
	saveSession(t, store, "new", canon, "tab\there\nnewline\x1b[0m", t0.Add(time.Hour))
	saveSession(t, store, "other", "/elsewhere", "not here", t0.Add(2*time.Hour))
	got := complete(t, string(kindSession), "--cwd", cwd)
	if len(got) != 2 || !strings.HasPrefix(got[0], "new\t") || !strings.HasPrefix(got[1], "old\t") {
		t.Fatalf("order %q", got)
	}
	if want := t0.Add(time.Hour).Local().Format(updatedLayout) + " tab here newline [0m"; got[0] != "new\t"+want {
		t.Fatalf("description %q want %q", got[0], want)
	}
	if strings.ContainsAny(strings.Join(got, ""), "\x1b\r") || strings.Count(got[0], "\t") != 1 {
		t.Fatalf("control characters in %q", got)
	}
}

func TestCompleteSessionsCapAndDescriptionLimit(t *testing.T) {
	cwd := completeEnv(t, completeConfigYAML)
	dir, _ := session.DefaultDir()
	store, canon := session.Store{Dir: dir}, session.CanonicalDir(cwd)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	long := strings.Repeat("é", 200)
	for i := range maxCompleteSessions + 5 {
		saveSession(t, store, "s"+string(rune('a'+i/26))+string(rune('a'+i%26)), canon, long, base.Add(time.Duration(i)*time.Minute))
	}
	got := complete(t, string(kindSession), "--cwd", cwd)
	if len(got) != maxCompleteSessions {
		t.Fatalf("%d lines, want %d", len(got), maxCompleteSessions)
	}
	if !strings.HasPrefix(got[0], "scc\t") {
		t.Fatalf("newest first: %q", got[0])
	}
	if desc := got[0][strings.Index(got[0], "\t")+1:]; utf8.RuneCountInString(desc) > maxCandidateDesc {
		t.Fatalf("description has %d runes", utf8.RuneCountInString(desc))
	}
}

func TestCompleteIsQuietOnFailure(t *testing.T) {
	cwd := completeEnv(t, "providers: [")
	for _, kind := range []valueKind{kindAgent, kindModel, kindProfile, kindProvider, kindSignin} {
		wantLines(t, complete(t, string(kind), "--cwd", cwd))
	}
	completeEnv(t, "")
	for _, kind := range []valueKind{kindAgent, kindModel, kindProfile, kindProvider, kindSignin, kindSession} {
		wantLines(t, complete(t, string(kind)))
	}
	completeEnv(t, completeConfigYAML)
	wantLines(t, complete(t, "nonsense"))
	wantLines(t, complete(t, string(kindDir)))
	wantLines(t, complete(t))
	wantLines(t, complete(t, string(kindAgent), "--bogus"))
	wantLines(t, complete(t, string(kindAgent), "--cwd", filepath.Join(t.TempDir(), "missing")))
	wantLines(t, complete(t, string(kindSession), "--cwd", filepath.Join(t.TempDir(), "missing")))
}

func TestCleanCandidate(t *testing.T) {
	if got := cleanCandidate("a\tb\n\x1b c\r", ""); got != "abc" {
		t.Errorf("name %q", got)
	}
	if got := cleanCandidate(" a\tb\n\x00c  d ", " "); got != "a b c d" {
		t.Errorf("description %q", got)
	}
}
