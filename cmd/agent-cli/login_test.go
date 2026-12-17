package main

import (
	"bytes"
	"net/url"
	"strings"
	"testing"

	"github.com/semiherdogan/agent-cli/internal/config"
	"github.com/semiherdogan/agent-cli/internal/subscription"
)

const (
	oneChatGPT  = "  plan:\n    type: chatgpt\n  x:\n    base_url: http://127.0.0.1:1\n"
	twoChatGPT  = "  plan:\n    type: chatgpt\n  work:\n    type: chatgpt\n"
	noneChatGPT = "  x:\n    base_url: http://127.0.0.1:1\n"
)

func TestResolveTarget(t *testing.T) {
	cfg := &config.Config{Providers: map[string]config.Provider{
		"a": {Type: config.ProviderChatGPT}, "b": {Type: config.ProviderChatGPT}, "o": {Type: config.ProviderOpenAI},
	}}
	if _, _, err := resolveTarget(cfg, "", subscription.Lookup); err == nil || !strings.Contains(err.Error(), "a, b") {
		t.Fatalf("several: %v", err)
	} else if _, ok := err.(usageError); !ok {
		t.Fatalf("several is not a usage error: %T", err)
	}
	if name, d, err := resolveTarget(cfg, "b", subscription.Lookup); err != nil || name != "b" || d.Title != "ChatGPT" {
		t.Fatalf("named: %s %v", name, err)
	}
	if _, _, err := resolveTarget(cfg, "nope", subscription.Lookup); err == nil || !strings.Contains(err.Error(), `unknown provider "nope"`) {
		t.Fatalf("unknown: %v", err)
	}
	if _, _, err := resolveTarget(cfg, "o", subscription.Lookup); err == nil || !strings.Contains(err.Error(), "has no sign-in") {
		t.Fatalf("not a subscription: %v", err)
	}
	delete(cfg.Providers, "b")
	if name, _, err := resolveTarget(cfg, "", subscription.Lookup); err != nil || name != "a" {
		t.Fatalf("one: %s %v", name, err)
	}
	delete(cfg.Providers, "a")
	if _, _, err := resolveTarget(cfg, "", subscription.Lookup); err == nil || !strings.Contains(err.Error(), "no provider of type chatgpt") {
		t.Fatalf("none: %v", err)
	}
}

func TestLoginCommandOutput(t *testing.T) {
	state := signinEnv(t, oneChatGPT)
	f := newFakeAuthServer(t)
	var out, errOut bytes.Buffer
	if code := loginWith(nil, &out, &errOut, f.signin(state, nil)); code != exitOK {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	got := out.String()
	for _, want := range []string{
		"Continue with ChatGPT\nhttps://auth.openai.com/api/accounts/authorize?",
		"Signed in to ChatGPT as me@example.com.",
		"use your ChatGPT plan's allowance",
		"Manage usage: https://chatgpt.com/settings/usage",
		"  plan/gpt-5.5  GPT-5.5",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %q:\n%s", want, got)
		}
	}
	assertNoSecrets(t, got, errOut.String())
}

func TestLoginModelsFailureIsWarning(t *testing.T) {
	state := signinEnv(t, oneChatGPT)
	f := newFakeAuthServer(t)
	f.modelsFail = true
	var out, errOut bytes.Buffer
	if code := loginWith([]string{"plan"}, &out, &errOut, f.signin(state, nil)); code != exitOK {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if !strings.Contains(errOut.String(), "warning: could not list the models") {
		t.Fatalf("stderr %q", errOut.String())
	}
}

func TestLoginUsageErrors(t *testing.T) {
	state := signinEnv(t, twoChatGPT)
	f := newFakeAuthServer(t)
	var out, errOut bytes.Buffer
	if code := loginWith(nil, &out, &errOut, f.signin(state, nil)); code != exitUsage || !strings.Contains(errOut.String(), "plan, work") {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	errOut.Reset()
	if code := loginWith([]string{"a", "b"}, &out, &errOut, f.signin(state, nil)); code != exitUsage {
		t.Fatalf("two names: exit %d", code)
	}
	if code := loginWith([]string{"--probe", "f", "plan"}, &out, &errOut, f.signin(state, nil)); code != exitUsage {
		t.Fatalf("probe without model: exit %d", code)
	}
	if strings.Contains(usage, "probe") {
		t.Fatal("the probe is in the usage text")
	}
}

func TestLogoutNotSignedIn(t *testing.T) {
	state := signinEnv(t, oneChatGPT)
	f := newFakeAuthServer(t)
	var out, errOut bytes.Buffer
	if code := logoutWith(nil, &out, &errOut, f.signin(state, nil)); code != exitOK || out.String() != "plan: not signed in\n" {
		t.Fatalf("exit %d out %q err %q", code, out.String(), errOut.String())
	}
}

func TestLogoutAfterLoginWarnsOnRevokeFailure(t *testing.T) {
	state := signinEnv(t, oneChatGPT)
	f := newFakeAuthServer(t)
	s := f.signin(state, nil)
	var out, errOut bytes.Buffer
	if code := loginWith(nil, &out, &errOut, s); code != exitOK {
		t.Fatalf("login exit %d: %s", code, errOut.String())
	}
	out.Reset()
	if code := logoutWith([]string{"plan"}, &out, &errOut, s); code != exitOK || out.String() != "plan: signed out\n" {
		t.Fatalf("exit %d out %q", code, out.String())
	}
	if !strings.Contains(errOut.String(), "warning: could not revoke") {
		t.Fatalf("stderr %q", errOut.String())
	}
	assertNoSecrets(t, out.String(), errOut.String())
	acct, err := subscription.AccountOf(s.store(state), "plan")
	if err != nil || acct.SignedIn {
		t.Fatalf("account %+v err %v", acct, err)
	}
}

// Every failure path keeps the access token, refresh token and code out of the output.
func TestSigninRedaction(t *testing.T) {
	cases := map[string]func(f *fakeAuthServer) func(url.Values){
		"token error echoing secrets": func(f *fakeAuthServer) func(url.Values) {
			f.tokenStatus = 400
			f.tokenBody = `{"error":"invalid_grant","detail":"` + fakeAuthCode + `","refresh_token":"` + fakeRefreshToken + `"}`
			return nil
		},
		"token body not JSON": func(f *fakeAuthServer) func(url.Values) {
			f.tokenStatus, f.tokenBody = 500, fakeAccessToken+" "+fakeAuthCode
			return nil
		},
		"bad client id": func(f *fakeAuthServer) func(url.Values) {
			return func(q url.Values) { q.Set("client_id", "x_"+fakeAuthCode) }
		},
		"authorization error": func(f *fakeAuthServer) func(url.Values) {
			return func(q url.Values) { q.Set("error", "access_denied") }
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			state := signinEnv(t, oneChatGPT)
			f := newFakeAuthServer(t)
			cb := setup(f)
			var out, errOut bytes.Buffer
			if code := loginWith(nil, &out, &errOut, f.signin(state, cb)); code != exitError {
				t.Fatalf("exit %d: %s", code, errOut.String())
			}
			assertNoSecrets(t, out.String(), errOut.String())
		})
	}
}

func TestRunChatGPTNotUsableYet(t *testing.T) {
	signinEnv(t, oneChatGPT)
	var out, errOut bytes.Buffer
	code := run([]string{cmdRun, "--model", "plan/gpt-5.5", "--cwd", t.TempDir(), "hi"}, strings.NewReader(""), &out, &errOut)
	if code != exitError || !strings.Contains(errOut.String(), "provider type chatgpt is not usable for requests yet") {
		t.Fatalf("exit %d stderr %q", code, errOut.String())
	}
}
