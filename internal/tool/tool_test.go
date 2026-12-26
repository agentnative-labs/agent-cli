package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/config"
	"github.com/agentnative-labs/agent-cli/internal/guard"
)

const testAgent = "default"

var allowAll = guard.Guard{Command: "/usr/bin/true", Timeout: 5 * time.Second}

func run(t *testing.T, tl Tool, args any) Result {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	return NewRegistry(tl).Run(context.Background(), tl.Name(), Call{Agent: testAgent, Args: raw})
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

type args map[string]any

func TestRead(t *testing.T) {
	dir := t.TempDir()
	var b strings.Builder
	for i := 1; i <= 2500; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	writeFile(t, filepath.Join(dir, "big.txt"), b.String())
	rd := Read{Cwd: dir}

	res := run(t, rd, args{ArgPath: "big.txt"})
	if res.IsError || strings.Count(res.Text, "\n") != readMaxLines+1 || !strings.Contains(res.Text, "offset=2001") {
		t.Fatalf("default page: error=%v lines=%d tail=%q", res.IsError, strings.Count(res.Text, "\n"), res.Text[len(res.Text)-120:])
	}
	if !strings.HasPrefix(res.Text, "     1\tline 1\n") {
		t.Fatalf("no line numbers: %q", res.Text[:30])
	}
	res = run(t, rd, args{ArgPath: "big.txt", ArgOffset: 2001})
	if res.IsError || !strings.HasPrefix(res.Text, "  2001\tline 2001\n") || strings.Contains(res.Text, "more lines") {
		t.Fatalf("offset page: %q", res.Text[:40])
	}
	res = run(t, rd, args{ArgPath: "big.txt", ArgOffset: 10, ArgLimit: 2})
	if res.Text != "    10\tline 10\n    11\tline 11\n[more lines follow: showed lines 10-11; call read with offset=12 to continue]\n" {
		t.Fatalf("limit: %q", res.Text)
	}
	if res := run(t, rd, args{ArgPath: "big.txt", ArgOffset: 2499, ArgLimit: 2}); strings.Contains(res.Text, "more lines") {
		t.Fatalf("last page: %q", res.Text)
	}
	if res := run(t, rd, args{ArgPath: "big.txt", ArgOffset: 9999}); !res.IsError {
		t.Fatal("offset past end accepted")
	}

	writeFile(t, filepath.Join(dir, "wide.txt"), strings.Repeat(strings.Repeat("w", 200)+"\n", 1000))
	res = run(t, rd, args{ArgPath: filepath.Join(dir, "wide.txt")})
	if len(res.Text) > readMaxBytes+200 || !strings.Contains(res.Text, "more lines follow") {
		t.Fatalf("byte cap: %d bytes", len(res.Text))
	}

	writeFile(t, filepath.Join(dir, "bin"), "abc\x00def")
	if res := run(t, rd, args{ArgPath: "bin"}); !res.IsError || !strings.Contains(res.Text, "binary") {
		t.Fatalf("binary: %+v", res)
	}
}

func TestEditRules(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "f.txt")
	ed := Edit{Cwd: dir}
	writeFile(t, path, "a x a x a\n")
	cases := []struct {
		args    args
		wantErr string
	}{
		{args{ArgPath: "f.txt", ArgOldString: "zzz", ArgNewString: "y"}, "not found"},
		{args{ArgPath: "f.txt", ArgOldString: "a", ArgNewString: "a"}, "identical"},
		{args{ArgPath: "f.txt", ArgOldString: "a", ArgNewString: "b"}, "matches 3 times"},
	}
	for _, tc := range cases {
		res := run(t, ed, tc.args)
		if !res.IsError || !strings.Contains(res.Text, tc.wantErr) {
			t.Fatalf("%v: %+v", tc.args, res)
		}
	}
	if res := run(t, ed, args{ArgPath: "f.txt", ArgOldString: "a", ArgNewString: "b", ArgReplaceAll: true}); res.IsError {
		t.Fatal(res.Text)
	}
	if res := run(t, ed, args{ArgPath: "f.txt", ArgOldString: "b x b x", ArgNewString: "c"}); res.IsError {
		t.Fatal(res.Text)
	}
	if got := readFile(t, path); got != "c b\n" {
		t.Fatalf("content %q", got)
	}
}

func TestWriteModeAndDirs(t *testing.T) {
	dir := t.TempDir()
	wr := Write{Cwd: dir}
	if res := run(t, wr, args{ArgPath: "a/b/new.txt", ArgContent: "hi"}); res.IsError {
		t.Fatal(res.Text)
	}
	if got := readFile(t, filepath.Join(dir, "a/b/new.txt")); got != "hi" {
		t.Fatalf("content %q", got)
	}
	script := filepath.Join(dir, "run.sh")
	writeFile(t, script, "old")
	if err := os.Chmod(script, 0o750); err != nil {
		t.Fatal(err)
	}
	run(t, wr, args{ArgPath: "run.sh", ArgContent: "new"})
	run(t, Edit{Cwd: dir}, args{ArgPath: "run.sh", ArgOldString: "new", ArgNewString: "newer"})
	fi, err := os.Stat(script)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o750 || readFile(t, script) != "newer" {
		t.Fatalf("mode %v content %q", fi.Mode().Perm(), readFile(t, script))
	}
}

func TestWriteAtomic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "f.txt")
	contents := []string{strings.Repeat("A", 1<<20), strings.Repeat("B", 1<<20)}
	writeFile(t, path, contents[0])
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			data, err := os.ReadFile(path)
			if got := string(data); err != nil || (got != contents[0] && got != contents[1]) {
				t.Errorf("reader saw partial content of %d bytes", len(got))
				return
			}
		}
	})
	wr := Write{Cwd: dir}
	for i := range 40 {
		if res := run(t, wr, args{ArgPath: "f.txt", ArgContent: contents[i%2]}); res.IsError {
			t.Fatal(res.Text)
		}
	}
	close(stop)
	wg.Wait()
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("leftover files: %v", entries)
	}
}

func TestConcurrentEditsThroughAliases(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "Real")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	const n = 40
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "line-%d\n", i)
	}
	writeFile(t, filepath.Join(real, "File.txt"), b.String())

	aliases := []string{"Real/File.txt", "link/File.txt"}
	if _, err := os.Stat(filepath.Join(dir, "real/file.txt")); err == nil {
		aliases = append(aliases, "real/file.txt", "LINK/FILE.TXT")
	}
	ed := Edit{Cwd: dir}
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			res := run(t, ed, args{ArgPath: aliases[i%len(aliases)], ArgOldString: "line-" + strconv.Itoa(i) + "\n", ArgNewString: "done-" + strconv.Itoa(i) + "\n"})
			if res.IsError {
				t.Error(res.Text)
			}
		})
	}
	wg.Wait()
	got := readFile(t, filepath.Join(real, "File.txt"))
	if strings.Contains(got, "line-") || strings.Count(got, "done-") != n {
		t.Fatalf("lost updates:\n%s", got)
	}
}

func TestArgumentValidation(t *testing.T) {
	reg := NewRegistry(Read{Cwd: t.TempDir()}, panicTool{})
	cases := []struct{ name, args, want string }{
		{ReadName, `{"path":`, "invalid arguments"},
		{ReadName, `{}`, "missing required field"},
		{ReadName, `{"path":null}`, "missing required field"},
		{ReadName, `{"path":"x","bogus":1}`, "unknown field"},
		{ReadName, `{"path":7}`, "invalid arguments"},
		{"nope", `{}`, "unknown tool"},
		{"panic", `{}`, "panicked"},
	}
	for _, tc := range cases {
		res := reg.Run(context.Background(), tc.name, Call{Agent: testAgent, Args: json.RawMessage(tc.args)})
		if !res.IsError || !strings.Contains(res.Text, tc.want) {
			t.Fatalf("%s %s: %+v", tc.name, tc.args, res)
		}
	}
}

type panicTool struct{}

func (panicTool) Name() string                     { return "panic" }
func (panicTool) Description() string              { return "" }
func (panicTool) Schema() Schema                   { return Schema{} }
func (panicTool) Run(context.Context, Call) Result { panic("boom") }

func bash(dir string) Bash {
	return Bash{Cwd: dir, Guard: allowAll, Timeout: 10 * time.Second, MaxTimeout: 10 * time.Second}
}

func TestBashBasics(t *testing.T) {
	dir := t.TempDir()
	res := run(t, bash(dir), args{ArgCommand: "pwd; echo err >&2; echo $GIT_TERMINAL_PROMPT"})
	if res.IsError || res.Text != dir+"\nerr\n0\n" {
		t.Fatalf("%+v", res)
	}
	res = run(t, bash(dir), args{ArgCommand: "echo out; exit 3"})
	if !res.IsError || !strings.Contains(res.Text, "out") || !strings.Contains(res.Text, "exit code 3") {
		t.Fatalf("%+v", res)
	}
}

func TestBashStdinAndBackground(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	t.Cleanup(func() { killPidFile(pidFile) })
	for _, cmd := range []string{"cat; read x; echo got:$x", "sleep 30 & echo $! > pid; echo started"} {
		start := time.Now()
		res := run(t, bash(dir), args{ArgCommand: cmd})
		if res.IsError || time.Since(start) > 3*time.Second {
			t.Fatalf("%q: %+v after %s", cmd, res, time.Since(start))
		}
	}
}

func TestBashTimeoutKillsGroup(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	t.Cleanup(func() { killPidFile(pidFile) })
	b := bash(dir)
	b.MaxTimeout = time.Second
	start := time.Now()
	res := run(t, b, args{ArgCommand: "sleep 30 & echo $! > pid; sleep 30", ArgTimeout: 100})
	if !res.IsError || !strings.Contains(res.Text, "timed out after 1s") || time.Since(start) > 5*time.Second {
		t.Fatalf("%+v after %s", res, time.Since(start))
	}
	pid := readPid(t, pidFile)
	deadline := time.Now().Add(3 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			t.Fatalf("background process %d survived the timeout", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestBashCancel(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	res := NewRegistry(bash(t.TempDir())).Run(ctx, BashName, Call{Agent: testAgent, Args: json.RawMessage(`{"command":"sleep 30"}`)})
	if !res.IsError || !strings.Contains(res.Text, "cancelled") || time.Since(start) > 3*time.Second {
		t.Fatalf("%+v after %s", res, time.Since(start))
	}
}

func TestBashOutputCap(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	res := run(t, bash(t.TempDir()), args{ArgCommand: "seq 1 100000; echo END"})
	if len(res.Text) > bashMaxOutput+500 || !strings.Contains(res.Text, "bytes of output omitted") || !strings.HasSuffix(res.Text, "END\n") || !strings.HasPrefix(res.Text, "1\n2\n") {
		t.Fatalf("len %d head %q tail %q", len(res.Text), res.Text[:10], res.Text[len(res.Text)-10:])
	}
}

func TestBashHidesProviderSecrets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	src := "default_model: p/m\nproviders:\n  p:\n    base_url: http://127.0.0.1\n    api_key_env: AGENT_CLI_TEST_KEY\n    headers:\n      X-Token: \"t ${AGENT_CLI_TEST_HEADER}\"\n"
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_CLI_TEST_KEY", "key-value")
	t.Setenv("AGENT_CLI_TEST_HEADER", "header-value")
	t.Setenv("AGENT_CLI_TEST_PLAIN", "plain-value")
	b := bash(t.TempDir())
	b.HiddenEnv = cfg.SecretEnv()
	res := run(t, b, args{ArgCommand: "env"})
	if res.IsError || strings.Contains(res.Text, "AGENT_CLI_TEST_KEY") || strings.Contains(res.Text, "AGENT_CLI_TEST_HEADER") || !strings.Contains(res.Text, "AGENT_CLI_TEST_PLAIN=plain-value") {
		t.Fatalf("%+v", res)
	}
}

func TestBashGuardBlocks(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "guard")
	writeFile(t, script, "#!/bin/sh\necho 'agent-guard: blocked for agent default' >&2\nexit 2\n")
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	b := bash(dir)
	b.Guard = guard.Guard{Command: script, Timeout: 5 * time.Second}
	res := run(t, b, args{ArgCommand: "touch marker"})
	if !res.IsError || !strings.Contains(res.Text, "blocked for agent default") {
		t.Fatalf("%+v", res)
	}
	if _, err := os.Stat(filepath.Join(dir, "marker")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("blocked command ran")
	}
}

func readPid(t *testing.T, path string) int {
	t.Helper()
	pid, err := strconv.Atoi(strings.TrimSpace(readFile(t, path)))
	if err != nil {
		t.Fatal(err)
	}
	return pid
}

func killPidFile(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	if pid, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
}
