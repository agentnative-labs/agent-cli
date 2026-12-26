package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/config"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/subscription"
	"github.com/agentnative-labs/agent-cli/internal/tool"
	"github.com/agentnative-labs/agent-cli/internal/tui"
)

// runPlan runs plan/gpt-5.5 headless through the given sign-in surroundings.
func runPlan(t *testing.T, s signin, cwd string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = runCommand(append([]string{"--model", "plan/gpt-5.5", "--cwd", cwd}, args...), strings.NewReader(""), &out, &errOut, s)
	return code, out.String(), errOut.String()
}

func TestRunChatGPTProvider(t *testing.T) {
	state := signinEnv(t, oneChatGPT)
	f := newFakeAuthServer(t)
	s := f.signin(state, nil)
	if code := loginWith(nil, io.Discard, io.Discard, s); code != exitOK {
		t.Fatalf("login exit %d", code)
	}
	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "note.txt"), []byte("file-body-42"), 0o600); err != nil {
		t.Fatal(err)
	}
	call := llmtest.Call("call_1", tool.ReadName, `{"path":"note.txt"}`)
	f.responses = []string{
		llmtest.Events(llmtest.RespItemDone(llmtest.RespCallItem("fc_1", call)), llmtest.RespCompleted(1, 1)),
		llmtest.Events(llmtest.RespTextDelta("m1", "plan answer"), llmtest.RespItemDone(llmtest.RespMessageItem("m1", "plan answer")), llmtest.RespCompleted(1, 1)),
	}
	code, out, errOut := runPlan(t, s, cwd, "--json", "read the note")
	if code != exitOK || !strings.Contains(out, "plan answer") {
		t.Fatalf("exit %d out %q err %q", code, out, errOut)
	}
	if len(f.requests) != 2 || !strings.Contains(string(f.requests[1]), "function_call_output") || !strings.Contains(string(f.requests[1]), "file-body-42") {
		t.Fatalf("requests %q", f.requests)
	}
	assertNoSecrets(t, out, errOut)
}

func TestRunChatGPTNotSignedIn(t *testing.T) {
	state := signinEnv(t, oneChatGPT)
	f := newFakeAuthServer(t)
	code, out, errOut := runPlan(t, f.signin(state, nil), t.TempDir(), "hi")
	if code != exitError || !strings.Contains(errOut, "provider plan: not signed in; sign in with /login plan in chat or agent-cli login plan") {
		t.Fatalf("exit %d out %q err %q", code, out, errOut)
	}
}

// chatHooks starts a chat the way the binary does and returns its sign-in wiring.
func chatHooks(t *testing.T, s signin) (*subscription.Sources, tui.Options) {
	t.Helper()
	params, opts, err := newChatWith(chatFlags{cwd: t.TempDir()}, io.Discard, s)
	if err != nil {
		t.Fatal(err)
	}
	sources, ok := params.Subscriptions.(*subscription.Sources)
	if !ok || opts.Login == nil || opts.Logout == nil || opts.SigninProviders == nil {
		t.Fatalf("sign-in not wired: %T", params.Subscriptions)
	}
	return sources, opts
}

func auth(t *testing.T, sources agent.Subscriptions) any {
	t.Helper()
	ep, ok := sources.Endpoint("plan", config.ProviderChatGPT)
	if !ok {
		t.Fatal("no endpoint")
	}
	return ep.Auth
}

func TestChatSigninHooksForget(t *testing.T) {
	state := signinEnv(t, oneChatGPT)
	f := newFakeAuthServer(t)
	sources, opts := chatHooks(t, f.signin(state, nil))
	if got := opts.SigninProviders(); !slices.Equal(got, []string{"plan"}) {
		t.Fatalf("providers %q", got)
	}
	before := auth(t, sources)
	var lines []string
	if err := opts.Login(context.Background(), "plan", func(l string) { lines = append(lines, l) }); err != nil {
		t.Fatal(err)
	}
	afterLogin := auth(t, sources)
	if afterLogin == before {
		t.Fatal("login kept the cached source")
	}
	if len(lines) < 2 || lines[0] != "Continue with ChatGPT" || !strings.HasPrefix(lines[1], "https://auth.openai.com/api/accounts/authorize?") ||
		!slices.Contains(lines, "Signed in to ChatGPT as me@example.com.") || !slices.Contains(lines, "  plan/gpt-5.5  GPT-5.5") {
		t.Fatalf("lines %q", lines)
	}
	text, err := opts.Logout(context.Background(), "plan")
	if err != nil || !strings.Contains(text, "plan: signed out") || !strings.Contains(text, "warning: could not revoke") {
		t.Fatalf("logout %q %v", text, err)
	}
	if auth(t, sources) == afterLogin {
		t.Fatal("logout kept the cached source")
	}
	assertNoSecrets(t, append(lines, text)...)
}

func TestChatLoginModelsFailureIsWarning(t *testing.T) {
	state := signinEnv(t, oneChatGPT)
	f := newFakeAuthServer(t)
	f.modelsFail = true
	_, opts := chatHooks(t, f.signin(state, nil))
	var lines []string
	if err := opts.Login(context.Background(), "", func(l string) { lines = append(lines, l) }); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(lines, func(l string) bool { return strings.Contains(l, "warning: could not list the models") }) {
		t.Fatalf("lines %q", lines)
	}
	assertNoSecrets(t, lines...)
}

const doctorPlanConfig = `default_model: plan/gpt-5.5
providers:
  plan:
    type: chatgpt
guard:
  command: guardcmd
`

func TestDoctorSignin(t *testing.T) {
	expiry := time.Date(2026, 7, 8, 9, 10, 0, 0, time.UTC)
	cases := []struct {
		name string
		acct subscription.Account
		err  error
		want []string
	}{
		{"signed in", subscription.Account{SignedIn: true, Email: "me@example.com", Expiry: expiry},
			nil, []string{statusOK, "provider plan", "signed in as me@example.com, token valid until " + expiry.Local().Format(expiryLayout)}},
		{"not signed in", subscription.Account{Email: "me@example.com"}, nil, []string{statusMissing, "provider plan", "not signed in (run agent-cli login plan)"}},
		{"store error", subscription.Account{}, errors.New("keychain locked\nsecond line"), []string{statusProblem, "provider plan", "sign-in unreadable: keychain locked"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cwd := doctorEnv(t, doctorPlanConfig)
			look := presentLookups()
			var asked []string
			look.account = func(stateDir, name string) (subscription.Account, error) {
				asked = append(asked, stateDir, name)
				return tc.acct, tc.err
			}
			out := runDoctor(t, look, "--cwd", cwd)
			line(t, out, tc.want...)
			if want, _ := config.StateDir(); !slices.Equal(asked, []string{want, "plan"}) {
				t.Fatalf("asked %q", asked)
			}
			if strings.Contains(out, "no key configured") || strings.Contains(out, "second line") {
				t.Fatalf("report:\n%s", out)
			}
		})
	}
}
