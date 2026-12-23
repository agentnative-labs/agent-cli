package snapshot

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const (
	// GitProgram is the program looked up on PATH when Store.Git is empty.
	GitProgram = "git"
	// versionTimeout bounds git --version; the macOS shim fails at once when the tools are missing.
	versionTimeout = 3 * time.Second
	// stderrTail is how much of git's stderr an error quotes.
	stderrTail = 300

	lockFileName = "lock"
	lockFileMode = 0o600
	lockPoll     = 50 * time.Millisecond

	// gitLockSuffix marks git's own lock files, which a killed git leaves behind.
	gitLockSuffix  = ".lock"
	refsDirName    = "refs"
	packedRefsName = "packed-refs"

	devNull = "/dev/null"
)

// passedEnv are the only parent variables git sees, so no GIT_* setting of the
// user's shell can point it at the user's repository or configuration.
var passedEnv = []string{"PATH", "HOME", "TMPDIR", "LANG"}

const localePrefix = "LC_"

// fixedEnv isolates git from system and global configuration and makes pathspecs literal.
var fixedEnv = []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + devNull, "GIT_LITERAL_PATHSPECS=1", "GIT_TERMINAL_PROMPT=0"}

// configArgs switch off everything in git that could run user code or rewrite content.
var configArgs = []string{
	"-c", "core.fsmonitor=false",
	"-c", "core.hooksPath=" + devNull,
	"-c", "core.autocrlf=false",
	"-c", "core.quotepath=false",
	"-c", "core.untrackedCache=false",
	"-c", "gc.auto=0",
}

// FindGit returns the git program and its version line. An installed binary that fails
// to report a version, such as the macOS shim without the command line tools, is missing.
func FindGit(ctx context.Context, name string) (path, version string, err error) {
	path, err = exec.LookPath(name)
	if err != nil {
		return "", "", fmt.Errorf("%w: %s not found on PATH", ErrGitMissing, name)
	}
	ctx, cancel := context.WithTimeout(ctx, versionTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--version")
	cmd.Env = childEnv()
	out, err := cmd.Output()
	if err != nil || !strings.HasPrefix(string(out), "git version") {
		return "", "", fmt.Errorf("%w: %s --version failed (on macOS, install the command line tools)", ErrGitMissing, path)
	}
	return path, strings.TrimSpace(string(out)), nil
}

func childEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		for _, allowed := range passedEnv {
			if name == allowed {
				env = append(env, kv)
			}
		}
		if strings.HasPrefix(name, localePrefix) {
			env = append(env, kv)
		}
	}
	return append(env, fixedEnv...)
}

// repo is one project's private git directory with the project root as work tree.
type repo struct {
	git  string
	dir  string
	root string
	// index overrides indexFileName when set.
	index string
}

func (p repo) indexFile() string { return filepath.Join(p.dir, cmp.Or(p.index, indexFileName)) }

// command builds a git command that never reads the user's .git: the git dir, work tree,
// index and exclude file are all given explicitly.
func (p repo) command(ctx context.Context, args ...string) *exec.Cmd {
	excludes := devNull
	if fi, err := os.Stat(filepath.Join(p.root, userExcludeFile)); err == nil && fi.Mode().IsRegular() {
		excludes = filepath.Join(p.root, userExcludeFile)
	}
	full := []string{"--git-dir=" + p.dir, "--work-tree=" + p.root}
	full = append(full, configArgs...)
	full = append(full, "-c", "core.excludesFile="+excludes)
	cmd := exec.CommandContext(ctx, p.git, append(full, args...)...)
	cmd.Dir = p.root
	cmd.Env = append(childEnv(), "GIT_INDEX_FILE="+p.indexFile())
	cmd.WaitDelay = time.Second
	return cmd
}

// run feeds stdin and writes stdout to out; the error quotes the end of stderr.
func (p repo) run(ctx context.Context, stdin []byte, out io.Writer, args ...string) error {
	return runCmd(ctx, p.command(ctx, args...), stdin, out, args[0])
}

func runCmd(ctx context.Context, cmd *exec.Cmd, stdin []byte, out io.Writer, name string) error {
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = out, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > stderrTail {
			msg = msg[len(msg)-stderrTail:]
		}
		return fmt.Errorf("git %s: %w: %s", name, err, msg)
	}
	return nil
}

func (p repo) output(ctx context.Context, args ...string) ([]byte, error) {
	var out bytes.Buffer
	err := p.run(ctx, nil, &out, args...)
	return out.Bytes(), err
}

// lock takes an exclusive flock on the store's lock file, polling so ctx can end the wait.
// flock belongs to the open file, so goroutines of one process exclude each other too.
func lock(ctx context.Context, dir string) (unlock func(), err error) {
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, lockFileName), os.O_CREATE|os.O_RDWR, lockFileMode)
	if err != nil {
		return nil, err
	}
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() {
				_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
				_ = f.Close()
			}, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			_ = f.Close()
			return nil, err
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, ctx.Err()
		case <-time.After(lockPoll):
		}
	}
}

// removeStaleLocks deletes the lock files a git killed by the timeout left in the private
// directory dir. Only call it under the store lock: then no git of ours is running there.
func removeStaleLocks(dir string) error {
	for _, name := range []string{indexFileName, mixIndexFileName, packedRefsName, headFileName} {
		if err := os.Remove(filepath.Join(dir, name+gitLockSuffix)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	err := filepath.WalkDir(filepath.Join(dir, refsDirName), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(d.Name(), gitLockSuffix) {
			return err
		}
		return os.Remove(path)
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
