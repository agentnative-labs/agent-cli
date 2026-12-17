package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const probeSSE = `event: response.output_item.done
data: {"type":"response.output_item.done","item":{"id":"rs_1","type":"reasoning","encrypted_content":"enc"}}

event: response.output_item.done
data: {"type":"response.output_item.done","item":{"id":"fc_1","type":"function_call","call_id":"call_9","name":"get_time","arguments":"{\"zone\":\"UTC\"}"}}

event: response.completed
data: {"type":"response.completed","response":{"output":[{"id":"rs_1","type":"reasoning","encrypted_content":"enc"},{"id":"fc_1","type":"function_call","call_id":"call_9","name":"get_time","arguments":"{\"zone\":\"UTC\"}"}]}}

`

func TestProbeWritesRawResponses(t *testing.T) {
	state := signinEnv(t, oneChatGPT)
	f := newFakeAuthServer(t)
	s := f.signin(state, nil)
	var out, errOut bytes.Buffer
	if code := loginWith(nil, &out, &errOut, s); code != exitOK {
		t.Fatalf("login exit %d: %s", code, errOut.String())
	}
	f.responses = []string{probeSSE, "data: {\"type\":\"response.completed\"}\n\n"}
	file := filepath.Join(t.TempDir(), "probe.txt")
	out.Reset()
	args := []string{"--probe", file, "--probe-model", "gpt-5.5", "--probe-followup", "plan"}
	if code := loginWith(args, &out, &errOut, s); code != exitOK {
		t.Fatalf("probe exit %d: %s", code, errOut.String())
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(file); fi.Mode().Perm() != probeFileMode {
		t.Fatalf("mode %o", fi.Mode().Perm())
	}
	text := string(data)
	if !strings.HasPrefix(text, "HTTP/1.1 200 OK\n") || !strings.Contains(text, "X-Request-Id: req-1") ||
		strings.Contains(strings.ToLower(text), "set-cookie") || !strings.Contains(text, probeSeparator) || !strings.Contains(text, `"call_9"`) {
		t.Fatalf("probe file:\n%s", text)
	}
	assertNoSecrets(t, text, out.String(), errOut.String())
	if !strings.Contains(out.String(), file+"\nHTTP 200\nfollow-up HTTP 200\n") {
		t.Fatalf("stdout %q", out.String())
	}

	var first, second struct {
		Model  string            `json:"model"`
		Stream bool              `json:"stream"`
		Input  []json.RawMessage `json:"input"`
	}
	if err := json.Unmarshal(f.requests[0], &first); err != nil || first.Model != "gpt-5.5" || !first.Stream || len(first.Input) != 1 {
		t.Fatalf("first request %s", f.requests[0])
	}
	if err := json.Unmarshal(f.requests[1], &second); err != nil || len(second.Input) != 4 {
		t.Fatalf("second request %s", f.requests[1])
	}
	if string(second.Input[0]) != string(first.Input[0]) || bytes.Contains(f.requests[1], []byte(`"id"`)) ||
		string(second.Input[3]) != `{"call_id":"call_9","output":"12:00","type":"function_call_output"}` {
		t.Fatalf("second input %s", f.requests[1])
	}
}

func TestProbeNeedsSignIn(t *testing.T) {
	state := signinEnv(t, oneChatGPT)
	f := newFakeAuthServer(t)
	var out, errOut bytes.Buffer
	file := filepath.Join(t.TempDir(), "probe.txt")
	code := loginWith([]string{"--probe", file, "--probe-model", "m"}, &out, &errOut, f.signin(state, nil))
	if code != exitError || !strings.Contains(errOut.String(), "not signed in") {
		t.Fatalf("exit %d stderr %q", code, errOut.String())
	}
	if _, err := os.Stat(file); err == nil {
		t.Fatal("probe file written without a sign-in")
	}
}
