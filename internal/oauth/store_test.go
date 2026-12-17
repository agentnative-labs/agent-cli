package oauth

import (
	"bytes"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// fakeSecurity emulates the subset of security's commands the store uses, in memory,
// and records every invocation.
type fakeSecurity struct {
	items  map[string]string
	calls  [][]string
	stdins []string
	// fail, when set, is the result of every run.
	fail *CommandResult
	err  error
}

func newFakeSecurity() *fakeSecurity { return &fakeSecurity{items: map[string]string{}} }

func (f *fakeSecurity) run(args []string, stdin []byte) (CommandResult, error) {
	f.calls = append(f.calls, args)
	f.stdins = append(f.stdins, string(stdin))
	if f.err != nil {
		return CommandResult{}, f.err
	}
	if f.fail != nil {
		return *f.fail, nil
	}
	if len(args) == 1 && args[0] == securityInteractive {
		for line := range strings.Lines(string(stdin)) {
			f.exec(strings.Fields(line))
		}
		return CommandResult{}, nil
	}
	if args[0] == cmdFind {
		v, ok := f.items[args[2]]
		if !ok {
			return CommandResult{Stderr: []byte("security: SecKeychainSearchCopyNext: The specified item could not be found in the keychain.\n"), ExitCode: exitNotFound}, nil
		}
		return CommandResult{Stdout: []byte(v + "\n")}, nil
	}
	return CommandResult{ExitCode: 1}, nil
}

func (f *fakeSecurity) exec(w []string) {
	switch w[0] {
	case cmdAdd:
		f.items[w[3]] = w[7]
	case cmdDelete:
		delete(f.items, w[2])
	}
}

func TestKeychainSaveStdinAndArgv(t *testing.T) {
	f := newFakeSecurity()
	k := Keychain{Run: f.run}
	secret := []byte(`{"refresh_token":"` + fakeRefresh + `"}`)
	if err := k.Save("chatgpt", secret); err != nil {
		t.Fatal(err)
	}
	enc := base64.StdEncoding.EncodeToString(secret)
	wantStdin := "add-generic-password -U -a chatgpt/0 -s agent-cli-signin -w " + enc + "\n" +
		"add-generic-password -U -a chatgpt -s agent-cli-signin -w 1\n"
	if f.calls[1][0] != "-i" || len(f.calls[1]) != 1 || f.stdins[1] != wantStdin {
		t.Fatalf("interactive call %v stdin %q", f.calls[1], f.stdins[1])
	}
	for _, args := range f.calls {
		joined := strings.Join(args, " ")
		if strings.Contains(joined, fakeRefresh) || strings.Contains(joined, enc) {
			t.Fatalf("secret on the command line: %v", args)
		}
	}
	wantFind := "find-generic-password -a chatgpt -s agent-cli-signin -w"
	if strings.Join(f.calls[0], " ") != wantFind || f.stdins[0] != "" {
		t.Fatalf("find call %v", f.calls[0])
	}
}

func TestKeychainRoundTripChunksAndShrink(t *testing.T) {
	f := newFakeSecurity()
	k := Keychain{Run: f.run}
	big := []byte(strings.Repeat("a \"quoted\" 'single'\nline\\ with spaces ", 300))
	if err := k.Save("p", big); err != nil {
		t.Fatal(err)
	}
	n := len(split(base64.StdEncoding.EncodeToString(big)))
	if n < 3 || f.items["p"] != strconv.Itoa(n) {
		t.Fatalf("chunks %d, count item %q", n, f.items["p"])
	}
	for _, s := range f.stdins {
		for line := range strings.Lines(s) {
			if len(line) > securityMaxLine {
				t.Fatalf("line of %d bytes", len(line))
			}
		}
	}
	got, found, err := k.Load("p")
	if err != nil || !found || !bytes.Equal(got, big) {
		t.Fatalf("round trip: found %v err %v", found, err)
	}
	small := []byte(`{"a":"b c"}`)
	if err := k.Save("p", small); err != nil {
		t.Fatal(err)
	}
	if len(f.items) != 2 {
		t.Fatalf("stale chunks left: %v", keys(f.items))
	}
	if got, _, _ := k.Load("p"); !bytes.Equal(got, small) {
		t.Fatalf("got %q", got)
	}
}

func TestKeychainDelete(t *testing.T) {
	f := newFakeSecurity()
	k := Keychain{Run: f.run}
	if err := k.Delete("p"); err != nil || len(f.calls) != 1 {
		t.Fatalf("delete of nothing: %v, calls %v", err, f.calls)
	}
	if err := k.Save("p", []byte("x")); err != nil {
		t.Fatal(err)
	}
	f.calls, f.stdins = nil, nil
	if err := k.Delete("p"); err != nil {
		t.Fatal(err)
	}
	want := "delete-generic-password -a p -s agent-cli-signin\ndelete-generic-password -a p/0 -s agent-cli-signin\n"
	if f.stdins[1] != want || len(f.items) != 0 {
		t.Fatalf("stdin %q items %v", f.stdins[1], f.items)
	}
	if _, found, err := k.Load("p"); found || err != nil {
		t.Fatalf("found %v err %v", found, err)
	}
}

func TestKeychainErrors(t *testing.T) {
	k := Keychain{Run: (&fakeSecurity{err: ErrNoSecurityTool}).run}
	if _, _, err := k.Load("p"); !errors.Is(err, ErrNoSecurityTool) {
		t.Fatalf("missing binary: %v", err)
	}
	locked := &fakeSecurity{fail: &CommandResult{ExitCode: 36, Stderr: []byte("security: SecKeychainItemCopyContent: User interaction is not allowed.\n")}}
	if _, _, err := (Keychain{Run: locked.run}).Load("p"); !errors.Is(err, ErrKeychainLocked) {
		t.Fatalf("locked: %v", err)
	}
	f := newFakeSecurity()
	k = Keychain{Run: func(args []string, stdin []byte) (CommandResult, error) {
		if len(args) == 1 {
			// A failure that echoes the secret must not reach the error.
			return CommandResult{Stderr: []byte("unknown command \"" + strings.Fields(string(stdin))[7] + "\"\nadd-generic-password: returned 1\n")}, nil
		}
		return f.run(args, stdin)
	}}
	err := k.Save("p", []byte(fakeRefresh))
	if err == nil || strings.Contains(err.Error(), base64.StdEncoding.EncodeToString([]byte(fakeRefresh))) {
		t.Fatalf("err %v", err)
	}
	if err := k.Save("bad name", []byte("x")); err == nil {
		t.Fatal("name with a space accepted")
	}
}

func TestFileStore(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state", CredentialsDir)
	s := FileStore{Dir: dir}
	if _, found, err := s.Load("p"); found || err != nil {
		t.Fatalf("found %v err %v", found, err)
	}
	if err := s.Save("p", []byte("one")); err != nil {
		t.Fatal(err)
	}
	if err := s.Save("p", []byte("two")); err != nil {
		t.Fatal(err)
	}
	assertMode(t, dir, credentialsDirMode)
	assertMode(t, filepath.Join(dir, "p"), 0o600)
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("temp files left: %v", entries)
	}
	if got, _, _ := s.Load("p"); string(got) != "two" {
		t.Fatalf("got %q", got)
	}
	if err := s.Save("../escape", []byte("x")); err == nil {
		t.Fatal("path traversal accepted")
	}
	if err := s.Delete("p"); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete("p"); err != nil {
		t.Fatalf("second delete: %v", err)
	}
}

func TestNewStore(t *testing.T) {
	if _, ok := NewStore("darwin", "/x").(Keychain); !ok {
		t.Fatal("darwin does not use the keychain")
	}
	if s, ok := NewStore("linux", "/x").(FileStore); !ok || s.Dir != "/x/credentials" {
		t.Fatalf("linux store %#v", s)
	}
}

func assertMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != want {
		t.Fatalf("%s mode %o, want %o", path, fi.Mode().Perm(), want)
	}
}

func keys(m map[string]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}
