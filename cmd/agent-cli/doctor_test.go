package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/claudecode"
	"github.com/agentnative-labs/agent-cli/internal/config"
)

const (
	fakeKeyValue = "sk-doctor-distinct-9f3a1c"
	keyVar       = "DOCTOR_TEST_KEY"
	orgVar       = "DOCTOR_TEST_ORG"
)

const doctorConfig = `default_model: fake/model
image_model: fake/img
providers:
  fake:
    base_url: http://127.0.0.1:1
    api_key_env: DOCTOR_TEST_KEY
    headers:
      X-Org: ${DOCTOR_TEST_ORG}
  open:
    base_url: http://127.0.0.1:1
guard:
  command: guardcmd
`

func presentLookups() lookups {
	return lookups{
		ctags:   func([]string) (string, string, string) { return "/fake/ctags", "Universal Ctags 6.2.1", "" },
		browser: func() (string, string, bool) { return "lightpanda", "/fake/lightpanda", true },
		path:    func(c string) (string, error) { return "/fake/" + c, nil },
		claude:  func(string) (string, error) { return "", errors.New("unused") },
		git:     func() (string, string, error) { return "/fake/git", "git version 2.50.0", nil },

		latestRelease: func(context.Context) (string, error) { return fakeLatest, nil },
	}
}

// doctorEnv writes the config into a temp config home and isolates HOME and state.
func doctorEnv(t *testing.T, cfg string) (cwd string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv(config.EnvProfile, "")
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", home)
	if err := os.MkdirAll(filepath.Join(home, "agent-cli"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "agent-cli", "config.yaml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	return t.TempDir()
}

func runDoctor(t *testing.T, look lookups, args ...string) string {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if code := doctorWith(args, &stdout, &stderr, look); code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	return stdout.String()
}

// line returns the report line that contains all the given parts.
func line(t *testing.T, out string, parts ...string) string {
	t.Helper()
	for _, l := range strings.Split(out, "\n") {
		ok := true
		for _, p := range parts {
			ok = ok && strings.Contains(l, p)
		}
		if ok {
			return l
		}
	}
	t.Fatalf("no line with %q in:\n%s", parts, out)
	return ""
}

func TestDoctorAllPresent(t *testing.T) {
	cwd := doctorEnv(t, doctorConfig)
	t.Setenv(keyVar, fakeKeyValue)
	t.Setenv(orgVar, "acme")
	out := runDoctor(t, presentLookups(), "--cwd", cwd)
	if !strings.HasSuffix(out, "summary: 12 ok, 0 missing, 0 problem\n") {
		t.Errorf("summary:\n%s", out)
	}
	for _, want := range []string{"ok  ", "universal-ctags", "Universal Ctags 6.2.1", "/fake/guardcmd", "fake/img"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	line(t, out, statusOK, "provider open", "no key configured")
	line(t, out, "agents", "1 usable")
}

func TestDoctorEachItemMissing(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*lookups)
		// unset names the variable left unset; the other one is set.
		unset string
		want  []string
	}{
		{"ctags", func(l *lookups) {
			l.ctags = func([]string) (string, string, string) { return "", "", "no ctags program was found" }
		}, "", []string{statusMissing, "universal-ctags", "no ctags program was found", "outline"}},
		{"browser", func(l *lookups) { l.browser = func() (string, string, bool) { return "", "", false } },
			"", []string{statusMissing, "browser", "plain pages"}},
		{"guard", func(l *lookups) { l.path = func(string) (string, error) { return "", errors.New("nope") } },
			"", []string{statusMissing, "agent-guard", "guardcmd", "fails closed"}},
		{"git", func(l *lookups) {
			l.git = func() (string, string, error) {
				return "", "", errors.New("git is not available: git not found on PATH")
			}
		}, "", []string{statusMissing, "git", "not found on PATH", "review tracking"}},
		{"key variable", func(*lookups) {}, keyVar, []string{statusMissing, "api_key_env " + keyVar + " is not set"}},
		{"header variable", func(*lookups) {}, orgVar, []string{statusMissing, "header variable " + orgVar + " is not set"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cwd := doctorEnv(t, doctorConfig)
			for _, name := range []string{keyVar, orgVar} {
				if name != tc.unset {
					t.Setenv(name, fakeKeyValue)
				}
			}
			look := presentLookups()
			tc.mutate(&look)
			out := runDoctor(t, look, "--cwd", cwd)
			line(t, out, tc.want...)
			if !strings.HasSuffix(out, "summary: 11 ok, 1 missing, 0 problem\n") {
				t.Errorf("summary:\n%s", out)
			}
		})
	}
}

func TestDoctorKeyValueNeverPrinted(t *testing.T) {
	cwd := doctorEnv(t, doctorConfig)
	t.Setenv(keyVar, fakeKeyValue)
	t.Setenv(orgVar, fakeKeyValue)
	out := runDoctor(t, presentLookups(), "--cwd", cwd)
	line(t, out, statusOK, "api_key_env "+keyVar+" is set")
	line(t, out, statusOK, "header variable "+orgVar+" is set")
	if strings.Contains(out, fakeKeyValue) {
		t.Fatalf("output leaks a variable value:\n%s", out)
	}
	t.Setenv(keyVar, "")
	out = runDoctor(t, presentLookups(), "--cwd", cwd)
	line(t, out, statusMissing, keyVar+" is not set")
}

func TestDoctorConfigLoadErrorContinues(t *testing.T) {
	cwd := doctorEnv(t, "providers: [not, a, map\n")
	out := runDoctor(t, presentLookups(), "--cwd", cwd)
	line(t, out, statusProblem, "config")
	line(t, out, statusOK, "universal-ctags")
	line(t, out, statusOK, "browser")
	if strings.Contains(out, "provider ") || strings.Contains(out, "agents") {
		t.Errorf("config-dependent checks ran:\n%s", out)
	}
	if !strings.HasSuffix(out, "summary: 4 ok, 0 missing, 1 problem\n") {
		t.Errorf("summary:\n%s", out)
	}
}

func TestDoctorClaudeCommand(t *testing.T) {
	cwd := doctorEnv(t, "default_model: cc/haiku\nproviders:\n  cc:\n    type: claude-code\n    command: claude-doctor-fake\n")
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	look := presentLookups()
	look.claude = claudecode.FindBinary
	out := runDoctor(t, look, "--cwd", cwd)
	line(t, out, statusMissing, "provider cc", "claude-doctor-fake not found")
	if err := os.WriteFile(filepath.Join(dir, "claude-doctor-fake"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	out = runDoctor(t, look, "--cwd", cwd)
	line(t, out, statusOK, "provider cc", filepath.Join(dir, "claude-doctor-fake"))
}

func TestDoctorImageModel(t *testing.T) {
	cases := []struct {
		name, extra, status, want string
	}{
		{"unset", "", statusOK, "not set; the image tool is off"},
		{"good", "image_model: fake/img\n", statusOK, "fake/img"},
		{"unresolvable", "image_model: nope/img\n", statusProblem, `image_model "nope/img" does not resolve`},
		{"wrong type", "image_model: cc/haiku\n", statusProblem, "which has no images endpoint"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := "default_model: fake/model\n" + tc.extra +
				"providers:\n  fake:\n    base_url: http://127.0.0.1:1\n  cc:\n    type: claude-code\n    command: claude-doctor-fake\n"
			cwd := doctorEnv(t, cfg)
			out := runDoctor(t, presentLookups(), "--cwd", cwd)
			line(t, out, tc.status, "image_model", tc.want)
		})
	}
}

func TestDoctorLoaderWarningsAndCwd(t *testing.T) {
	cwd := doctorEnv(t, doctorConfig)
	t.Setenv(keyVar, fakeKeyValue)
	t.Setenv(orgVar, "acme")
	writeAgents(t, cwd, map[string]string{
		"helper.md": strings.Replace(helperAgent, "fake/model-h", "fake/model", 1),
		"bad.md":    "---\ninstructions: maybe\n---\nx",
	})
	// Run from another directory: only --cwd can make the project agents visible.
	out := runDoctor(t, presentLookups(), "--cwd", cwd)
	line(t, out, statusOK, "agents", "2 usable")
	line(t, out, statusProblem, "loader", "bad.md")
	if !strings.HasSuffix(out, "summary: 12 ok, 0 missing, 1 problem\n") {
		t.Errorf("summary:\n%s", out)
	}
}

func TestDoctorUsageError(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{cmdDoctor, "--bogus"}, nil, &stdout, &stderr); code != exitUsage {
		t.Fatalf("exit %d", code)
	}
}

func TestDoctorBadCwdIsAUsageError(t *testing.T) {
	doctorEnv(t, doctorConfig)
	file := filepath.Join(t.TempDir(), "file.txt")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, cwd := range []string{filepath.Join(t.TempDir(), "nope"), file} {
		var stdout, stderr bytes.Buffer
		if code := doctorWith([]string{"--cwd", cwd}, &stdout, &stderr, presentLookups()); code != exitUsage {
			t.Fatalf("%s: exit %d", cwd, code)
		}
		if stdout.Len() != 0 || !strings.Contains(stderr.String(), cwd) {
			t.Errorf("%s: stdout %q stderr %q", cwd, stdout.String(), stderr.String())
		}
	}
}
