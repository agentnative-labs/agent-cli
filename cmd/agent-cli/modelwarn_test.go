package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/config"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/modelcache"
)

const warnBaseURL = "http://127.0.0.1:1/v1"

func warnConfig(typ string) *config.Config {
	return &config.Config{
		Providers: map[string]config.Provider{"prov": {Type: typ, BaseURL: warnBaseURL}},
		Models:    map[string]string{"sol": "prov/gpt-6.1-sol", "stale": "prov/gone"},
	}
}

func warnModels(ids ...string) []modelcache.Model {
	var out []modelcache.Model
	for _, id := range ids {
		out = append(out, modelcache.Model{ID: id})
	}
	return out
}

// warnState caches a list for provider prov in a fresh state directory.
func warnState(t *testing.T, typ string, ids ...string) string {
	t.Helper()
	state := t.TempDir()
	p := config.Provider{Type: typ, BaseURL: warnBaseURL}
	if err := modelcache.NewStore(state).Save("prov", p, warnModels(ids...), fixedFetch); err != nil {
		t.Fatal(err)
	}
	return state
}

func TestUnknownModelWarningSuggestsExtensionsFirst(t *testing.T) {
	state := warnState(t, "", "gpt-6.1-sol", "gpt-6.1-terra", "gpt-6.1-so1", "gpt-5")
	got := unknownModelWarning(warnConfig(""), state, "prov/gpt-6.1-so")
	for _, want := range []string{
		"model prov/gpt-6.1-so is not in the list of provider prov fetched on 2026-03-04",
		"(did you mean gpt-6.1-so1, gpt-6.1-sol?)",
		"`agent-cli models prov`",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("warning lacks %q: %s", want, got)
		}
	}
	if strings.Contains(got, "terra") || strings.Contains(got, "gpt-5") {
		t.Errorf("distant ids suggested: %s", got)
	}
}

func TestUnknownModelWarningSuggestsByEditDistance(t *testing.T) {
	state := warnState(t, "", "gpt-6.1-sol", "gpt-6.1-terra", "claude-x")
	got := unknownModelWarning(warnConfig(""), state, "prov/gpt-6.1-sl")
	if !strings.Contains(got, "(did you mean gpt-6.1-sol?)") {
		t.Fatalf("no distance suggestion: %s", got)
	}
}

func TestUnknownModelWarningSuggestsIgnoringCase(t *testing.T) {
	state := warnState(t, "", "gpt-5", "gpt-5-mini", "claude-x")
	got := unknownModelWarning(warnConfig(""), state, "prov/GPT-5")
	if !strings.Contains(got, "is not in the list") || !strings.Contains(got, "(did you mean gpt-5, gpt-5-mini?)") {
		t.Fatalf("case difference: %s", got)
	}
	state = warnState(t, "", "Claude-Sonnet")
	got = unknownModelWarning(warnConfig(""), state, "prov/claude-sonet")
	if !strings.Contains(got, "(did you mean Claude-Sonnet?)") {
		t.Fatalf("case-insensitive distance: %s", got)
	}
}

func TestUnknownModelWarningWithoutAClosePeer(t *testing.T) {
	state := warnState(t, "", "gpt-6.1-sol", "claude-x")
	got := unknownModelWarning(warnConfig(""), state, "prov/zzzzzzzz")
	if !strings.Contains(got, "is not in the list") || strings.Contains(got, "did you mean") {
		t.Fatalf("warning %q", got)
	}
}

func TestUnknownModelWarningStaysSilent(t *testing.T) {
	state := warnState(t, "", "gpt-6.1-sol")
	cases := []struct{ name, state, ref string }{
		{"known id", state, "prov/gpt-6.1-sol"},
		{"alias into the list", state, "sol"},
		{"no cache entry", t.TempDir(), "prov/gpt-6.1-so"},
		{"no state directory", "", "prov/gpt-6.1-so"},
		{"unresolvable reference", state, "nothing"},
	}
	for _, tc := range cases {
		if got := unknownModelWarning(warnConfig(""), tc.state, tc.ref); got != "" {
			t.Errorf("%s: %s", tc.name, got)
		}
	}
	// A stale alias is still flagged: the alias resolves to an id that the list lacks.
	if got := unknownModelWarning(warnConfig(""), state, "stale"); !strings.Contains(got, "prov/gone") {
		t.Errorf("stale alias: %q", got)
	}
	cc := warnState(t, config.ProviderClaudeCode, "sonnet")
	if got := unknownModelWarning(warnConfig(config.ProviderClaudeCode), cc, "prov/opus"); got != "" {
		t.Errorf("claude-code: %s", got)
	}
}

func TestUnknownModelWarningIsCleanedOfControlCharacters(t *testing.T) {
	state := warnState(t, "", "plain\x1b[31mid", "other")
	got := unknownModelWarning(warnConfig(""), state, "prov/plain\x1b[31mid2\x07")
	if got == "" || strings.ContainsFunc(got, func(r rune) bool { return r < ' ' || r == 0x7f }) {
		t.Fatalf("warning %q", got)
	}
}

// startupEnv is a fake provider with a cached list that lacks the model typed in the test.
func startupEnv(t *testing.T) (cwd string) {
	t.Helper()
	srv, cwd, home := setupWith(t, llmtest.TextReply("ok"))
	t.Setenv("XDG_CONFIG_HOME", home)
	state := filepath.Join(os.Getenv("XDG_STATE_HOME"), "agent-cli")
	err := modelcache.NewStore(state).Save("fake", config.Provider{BaseURL: srv.URL}, warnModels("gpt-6.1-sol", "gpt-6.1-terra"), fixedFetch)
	if err != nil {
		t.Fatal(err)
	}
	return cwd
}

func TestRunWarnsOnStderrNotInJSON(t *testing.T) {
	cwd := startupEnv(t)
	var stdout, stderr bytes.Buffer
	args := []string{cmdRun, "--json", "--cwd", cwd, "--model", "fake/gpt-6.1-so", "hi"}
	if code := run(args, strings.NewReader(""), &stdout, &stderr); code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "warning: model fake/gpt-6.1-so is not in the list of provider fake") || !strings.Contains(stderr.String(), "did you mean gpt-6.1-sol") {
		t.Fatalf("stderr %q", stderr.String())
	}
	if strings.Contains(stdout.String(), "not in the list") {
		t.Fatalf("warning on stdout: %s", stdout.String())
	}
	for _, line := range strings.Split(strings.TrimSpace(stdout.String()), "\n") {
		if !strings.HasPrefix(line, "{") {
			t.Fatalf("non-JSON stdout line %q", line)
		}
	}
}

func TestRunKnownModelIsQuiet(t *testing.T) {
	cwd := startupEnv(t)
	var stdout, stderr bytes.Buffer
	args := []string{cmdRun, "--cwd", cwd, "--model", "fake/gpt-6.1-sol", "hi"}
	if code := run(args, strings.NewReader(""), &stdout, &stderr); code != exitOK || strings.Contains(stderr.String(), "not in the list") {
		t.Fatalf("exit %d stderr %q", code, stderr.String())
	}
}

func TestChatShowsTheWarningUnderTheHeader(t *testing.T) {
	cwd := startupEnv(t)
	_, opts, err := newChat(chatFlags{cwd: cwd, model: "fake/gpt-6.1-so"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if len(opts.Header) != 4 || !strings.Contains(opts.Header[3], "not in the list of provider fake") {
		t.Fatalf("header %q", opts.Header)
	}
	_, opts, err = newChat(chatFlags{cwd: cwd, model: "fake/gpt-6.1-sol"}, io.Discard)
	if err != nil || len(opts.Header) != 3 {
		t.Fatalf("known model: %v %q", err, opts.Header)
	}
}
