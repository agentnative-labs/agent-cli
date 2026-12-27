package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/config"
	"github.com/agentnative-labs/agent-cli/internal/guard"
	"github.com/agentnative-labs/agent-cli/internal/subscription"
)

func TestAgentsJSON(t *testing.T) {
	_, cwd := chatEnv(t)
	writeAgents(t, cwd, map[string]string{
		"helper.md": helperAgent,
		"broken.md": "---\ndescription: b\nmodel: nope\n---\nx",
		"bad.md":    "---\ntools: [teleport]\n---\nx",
	})
	var stdout, stderr bytes.Buffer
	if code := run([]string{cmdAgents, "--json", "--cwd", cwd}, nil, &stdout, &stderr); code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	var got []agentJSON
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("%v: %s", err, stdout.String())
	}
	if len(got) != 3 || got[0].Name != "broken" || got[1].Name != agent.DefaultName || got[2].Name != "helper" {
		t.Fatalf("agents %+v", got)
	}
	if b := got[0]; b.Error == "" || b.ModelRef != "" || b.Model != "nope" {
		t.Errorf("broken %+v", b)
	}
	if d := got[1]; d.Model != "" || d.ModelRef != "fake/model" || d.Source != agent.SourceEmbedded || d.Description == "" {
		t.Errorf("default %+v", d)
	}
	if want := (agentJSON{Name: "helper", Description: "answers questions", Model: "fake/model-h", ModelRef: "fake/model-h", Source: agent.SourceProject}); got[2] != want {
		t.Errorf("helper %+v, want %+v", got[2], want)
	}
	if strings.Count(stdout.String(), `"error"`) != 1 {
		t.Errorf("error not omitted: %s", stdout.String())
	}
	if !strings.Contains(stderr.String(), warningPrefix) || !strings.Contains(stderr.String(), "bad.md") {
		t.Errorf("load warnings not on stderr: %q", stderr.String())
	}
}

func TestAgentsJSONEmptyAndErrors(t *testing.T) {
	var buf bytes.Buffer
	if err := writeJSON(&buf, agentsJSON(&agent.Snapshot{Config: &config.Config{}, Catalog: &agent.Catalog{}})); err != nil || buf.String() != "[]\n" {
		t.Fatalf("%q %v", buf.String(), err)
	}
	doctorEnv(t, "providers: [not, a, map\n")
	for code, args := range map[int][]string{exitError: {"--json"}, exitUsage: {"--json", "--bogus"}} {
		var stdout, stderr bytes.Buffer
		if got := run(append([]string{cmdAgents}, args...), nil, &stdout, &stderr); got != code || stdout.Len() != 0 || stderr.Len() == 0 {
			t.Errorf("%v: exit %d stdout %q stderr %q", args, got, stdout.String(), stderr.String())
		}
	}
}

// doctorReport runs doctor --json; the release check must never be reached.
func doctorReport(t *testing.T, look lookups, args ...string) (int, doctorJSON, string, string) {
	t.Helper()
	look.latestRelease = func(context.Context) (string, error) {
		t.Error("doctor --json asked for the latest release")
		return "", errors.New("unused")
	}
	var stdout, stderr bytes.Buffer
	code := doctorWith(append([]string{"--json"}, args...), &stdout, &stderr, look)
	var out doctorJSON
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("%v: %q", err, stdout.String())
	}
	return code, out, stdout.String(), stderr.String()
}

func TestDoctorJSONRows(t *testing.T) {
	cwd := doctorEnv(t, doctorConfig)
	t.Setenv(keyVar, fakeKeyValue)
	t.Setenv(orgVar, fakeKeyValue)
	writeAgents(t, cwd, map[string]string{"bad.md": "---\ninstructions: maybe\n---\nx"})
	code, out, raw, errOut := doctorReport(t, presentLookups(), "--cwd", cwd)
	if code != exitOK || !out.Ready || out.Agent != agent.DefaultName || out.ModelRef != "fake/model" || errOut != "" {
		t.Fatalf("exit %d %+v stderr %q", code, out, errOut)
	}
	var kinds []rowKind
	for _, c := range out.Checks {
		kinds = append(kinds, c.Kind)
		if (c.Kind == rowProvider) != (c.Name != "") || c.Item == "" || c.Detail == "" {
			t.Errorf("row %+v", c)
		}
	}
	want := []rowKind{rowVersion, rowConfig, rowProvider, rowProvider, rowProvider, rowImageModel, rowGuard, rowCtags, rowBrowser, rowGit, rowAgents, rowSkills, rowLoader}
	if !slices.Equal(kinds, want) {
		t.Errorf("kinds %v, want %v", kinds, want)
	}
	if v := out.Checks[0]; v.Detail != version || v.Status != statusOK {
		t.Errorf("version row %+v", v)
	}
	if last := out.Checks[len(out.Checks)-1]; last.Status != statusProblem || !strings.Contains(last.Detail, "bad.md") {
		t.Errorf("loader row %+v", last)
	}
	if strings.Contains(raw, fakeKeyValue) {
		t.Errorf("a variable value leaked: %s", raw)
	}
}

func TestDoctorJSONReadiness(t *testing.T) {
	const multi = `default_model: keyed/m
providers:
  keyed:
    base_url: http://127.0.0.1:1
    api_key_env: DOCTOR_TEST_KEY
    headers:
      X-Org: ${DOCTOR_TEST_ORG}
  open:
    base_url: http://127.0.0.1:1
  plan:
    type: chatgpt
  cc:
    type: claude-code
`
	claudeBin := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(claudeBin, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	signedIn := func(l *lookups) {
		l.account = func(string, string) (subscription.Account, error) { return subscription.Account{SignedIn: true}, nil }
	}
	absent := func(l *lookups) {
		l.path = func(string) (string, error) { return "", errors.New("nope") }
		l.ctags = func([]string) (string, string, string) { return "", "", "none" }
		l.browser = func() (string, string, bool) { return "", "", false }
		l.git = func() (string, string, error) { return "", "", errors.New("nope") }
	}
	cases := []struct {
		name, cfg, agent string
		mutate           func(*lookups)
		unset            string
		ready            bool
		wantAgent, model string
		stderr           string
	}{
		{name: "all set", ready: true, wantAgent: "default", model: "keyed/m"},
		{name: "key variable unset", unset: keyVar, wantAgent: "default", model: "keyed/m"},
		{name: "header variable unset", unset: orgVar, wantAgent: "default", model: "keyed/m"},
		{name: "keyless provider beside a broken one", agent: "open", unset: keyVar, ready: true, wantAgent: "open", model: "open/m"},
		{name: "optional programs absent", mutate: absent, ready: true, wantAgent: "default", model: "keyed/m"},
		{name: "not signed in", agent: "plan", wantAgent: "plan", model: "plan/m"},
		{name: "signed in", agent: "plan", mutate: signedIn, ready: true, wantAgent: "plan", model: "plan/m"},
		{name: "claude missing", agent: "cc", wantAgent: "cc", model: "cc/m"},
		{name: "claude present", agent: "cc", mutate: func(l *lookups) { l.claude = func(string) (string, error) { return claudeBin, nil } }, ready: true, wantAgent: "cc", model: "cc/m"},
		{name: "unknown agent", agent: "ghost", wantAgent: "ghost", stderr: `agent "ghost" not found`},
		{name: "unresolved model", agent: "broken", wantAgent: "broken", stderr: `unknown model "nope"`},
		{name: "default agent of the config", cfg: "default_agent: open\n", ready: true, wantAgent: "open", model: "open/m"},
		{name: "broken config", cfg: "bogus_key: 1\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cwd := doctorEnv(t, tc.cfg+multi)
			files := map[string]string{"broken.md": "---\nmodel: nope\n---\nx"}
			for _, p := range []string{"open", "plan", "cc"} {
				files[p+".md"] = "---\nmodel: " + p + "/m\n---\nx"
			}
			writeAgents(t, cwd, files)
			t.Setenv(keyVar, fakeKeyValue)
			t.Setenv(orgVar, "acme")
			if tc.unset != "" {
				t.Setenv(tc.unset, "")
			}
			look := presentLookups()
			look.account = func(string, string) (subscription.Account, error) { return subscription.Account{}, nil }
			if tc.mutate != nil {
				tc.mutate(&look)
			}
			args := []string{"--cwd", cwd}
			if tc.agent != "" {
				args = append(args, "--agent", tc.agent)
			}
			code, out, _, errOut := doctorReport(t, look, args...)
			wantCode := exitError
			if tc.ready {
				wantCode = exitOK
			}
			if code != wantCode || out.Ready != tc.ready || out.Agent != tc.wantAgent || out.ModelRef != tc.model {
				t.Errorf("exit %d ready %v agent %q model %q", code, out.Ready, out.Agent, out.ModelRef)
			}
			if tc.stderr == "" && errOut != "" || !strings.Contains(errOut, tc.stderr) {
				t.Errorf("stderr %q, want %q", errOut, tc.stderr)
			}
		})
	}
}

func TestDoctorJSONClaudeCommand(t *testing.T) {
	const cfg = "default_model: cc/m\nproviders:\n  cc:\n    type: claude-code\n"
	dir := t.TempDir()
	plain := filepath.Join(dir, "claude")
	if err := os.WriteFile(plain, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct{ name, path, status, detail string }{
		{"directory", dir, statusProblem, "not a regular file"},
		{"not executable", plain, statusProblem, "no execute permission"},
		{"absent", filepath.Join(dir, "none"), statusMissing, "not found"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cwd := doctorEnv(t, cfg)
			look := presentLookups()
			look.claude = func(string) (string, error) { return tc.path, nil }
			code, out, _, _ := doctorReport(t, look, "--cwd", cwd)
			i := slices.IndexFunc(out.Checks, func(c checkJSON) bool { return c.Kind == rowProvider })
			if code != exitError || out.Ready || i < 0 || out.Checks[i].Status != tc.status || !strings.Contains(out.Checks[i].Detail, tc.detail) {
				t.Errorf("exit %d %+v", code, out)
			}
		})
	}
}

func TestDoctorAgentNeedsJSON(t *testing.T) {
	cwd := doctorEnv(t, doctorConfig)
	var stdout, stderr bytes.Buffer
	if code := doctorWith([]string{"--cwd", cwd, "--agent", "x"}, &stdout, &stderr, presentLookups()); code != exitUsage || stdout.Len() != 0 || !strings.Contains(stderr.String(), errDoctorAgent) {
		t.Fatalf("exit %d stdout %q stderr %q", code, stdout.String(), stderr.String())
	}
}

func TestDoctorGuardInstallHint(t *testing.T) {
	cwd := doctorEnv(t, doctorConfig)
	look := presentLookups()
	look.path = func(string) (string, error) { return "", errors.New("nope") }
	if l := line(t, runDoctor(t, look, "--cwd", cwd), "agent-guard"); !strings.HasSuffix(l, "; install: "+guard.InstallURL) {
		t.Fatalf("row %q", l)
	}
}
