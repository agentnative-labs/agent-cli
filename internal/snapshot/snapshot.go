// Package snapshot keeps content snapshots of a project tree as git trees in a private
// git directory under the state directory, and pins the trees a live run still needs. The
// user's own repository, index, refs and configuration are never used.
package snapshot

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultMaxFileSize skips larger files, which are rarely hand-written source.
	DefaultMaxFileSize = 2 << 20
	// DefaultMaxFiles aborts a snapshot of a tree whose ignore rules let too much through.
	DefaultMaxFiles = 20000
	// DefaultTimeout bounds one store operation, lock wait included.
	DefaultTimeout = 10 * time.Second

	storeDirName  = "snapshots"
	rootHashChars = 16
	dirMode       = 0o700
	fileMode      = 0o600

	indexFileName   = "agentcli-index"
	headFileName    = "HEAD"
	excludeFile     = "info/exclude"
	userExcludeFile = ".git/info/exclude"

	refFormatKey   = "init.defaultRefFormat"
	refFormatFiles = "files"
)

// defaultExcludes are dependency, build and system directories that are never snapshotted.
var defaultExcludes = []string{".git", "node_modules/", ".venv/", "venv/", "__pycache__/", "target/", "dist/", "build/", ".DS_Store"}

// excludedExtensions are raster images, which cannot be reviewed as a diff; SVG is text and
// can carry script, so it stays. They are matched here and not in info/exclude, where a
// .gitignore negation would override them.
var excludedExtensions = []string{".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".ico", ".tif", ".tiff", ".avif", ".heic"}

// excludedNames are dependency lock files: they are generated and cannot be reviewed as a diff.
var excludedNames = []string{"pnpm-lock.yaml", "package-lock.json", "npm-shrinkwrap.json", "yarn.lock", "bun.lock", "bun.lockb",
	"go.sum", "Cargo.lock", "composer.lock", "Gemfile.lock", "poetry.lock", "uv.lock", "Pipfile.lock"}

func excludedFile(path string) bool {
	return slices.Contains(excludedExtensions, strings.ToLower(filepath.Ext(path))) ||
		slices.Contains(excludedNames, filepath.Base(path))
}

var (
	ErrGitMissing   = errors.New("git is not available")
	ErrTooManyFiles = errors.New("too many files")
	ErrTimeout      = errors.New("snapshot timed out")
	ErrNoStateDir   = errors.New("no state directory")
)

// Store holds the snapshots of every project under StateDir. One Store is shared by a
// process; the zero limits mean the defaults.
type Store struct {
	StateDir    string
	MaxFiles    int
	MaxFileSize int64
	Timeout     time.Duration
	// Git is the program name or path; empty means git on PATH.
	Git string

	gitOnce sync.Once
	gitPath string
	gitErr  error

	mu       sync.Mutex
	disabled error
}

// Disable turns review tracking off for the process with the reason; it reports whether
// this was the first call, so the caller warns once.
func (s *Store) Disable(reason error) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.disabled != nil {
		return false
	}
	s.disabled = reason
	return true
}

// Disabled returns the reason tracking was turned off, nil while it is on.
func (s *Store) Disabled() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.disabled
}

// Available reports whether git can be used, checked once per Store.
func (s *Store) Available(ctx context.Context) error {
	s.gitOnce.Do(func() {
		name := s.Git
		if name == "" {
			name = GitProgram
		}
		// The result is kept, so one caller's cancellation must not decide it.
		s.gitPath, _, s.gitErr = FindGit(context.WithoutCancel(ctx), name)
	})
	return s.gitErr
}

// Dir is the private git directory of the project at root.
func (s *Store) Dir(root string) string {
	sum := sha256.Sum256([]byte(root))
	return filepath.Join(s.StateDir, storeDirName, hex.EncodeToString(sum[:])[:rootHashChars])
}

// with runs fn on the project's repository under the store lock and the operation timeout.
// init creates the repository when it does not exist; without it, fn gets ok false instead.
func (s *Store) with(ctx context.Context, root string, init bool, fn func(context.Context, repo, bool) error) error {
	if !filepath.IsAbs(s.StateDir) {
		return ErrNoStateDir
	}
	if err := s.Available(ctx); err != nil {
		return err
	}
	tctx, cancel := context.WithTimeout(ctx, s.timeout())
	defer cancel()
	p := repo{git: s.gitPath, dir: s.Dir(root), root: root}
	err := func() error {
		unlock, err := lock(tctx, p.dir)
		if err != nil {
			return err
		}
		defer unlock()
		if err := removeStaleLocks(p.dir); err != nil {
			return err
		}
		_, statErr := os.Stat(filepath.Join(p.dir, headFileName))
		exists := statErr == nil
		if !exists && init {
			if err := p.create(tctx); err != nil {
				return err
			}
			exists = true
		}
		return fn(tctx, p, exists)
	}()
	if err != nil && ctx.Err() == nil && errors.Is(tctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("%w after %s", ErrTimeout, s.timeout())
	}
	return err
}

// Take snapshots the tree at root and returns the git tree id.
func (s *Store) Take(ctx context.Context, root string) (tree string, err error) {
	err = s.with(ctx, root, true, func(ctx context.Context, p repo, _ bool) error {
		if err := p.writeExcludes(); err != nil {
			return err
		}
		if err := s.updateIndex(ctx, p); err != nil {
			return err
		}
		out, err := p.output(ctx, "write-tree")
		if err != nil {
			return err
		}
		p.pruneDaily(ctx)
		tree = string(bytes.TrimSpace(out))
		return nil
	})
	return tree, err
}

func (s *Store) timeout() time.Duration {
	if s.Timeout > 0 {
		return s.Timeout
	}
	return DefaultTimeout
}

// create initialises a bare repository without templates, so no sample hooks are copied.
func (p repo) create(ctx context.Context) error {
	if err := os.MkdirAll(p.dir, dirMode); err != nil {
		return err
	}
	if err := os.Chmod(filepath.Dir(p.dir), dirMode); err != nil {
		return err
	}
	// Not p.command: init takes the directory as its argument, not a work tree.
	// removeStalePins needs loose ref files, whatever format git defaults to. A -c setting, because
	// older git rejects --ref-format but ignores an unknown key.
	cmd := exec.CommandContext(ctx, p.git, "-c", refFormatKey+"="+refFormatFiles, "init", "--bare", "--quiet", "--template=", p.dir)
	cmd.Env = childEnv()
	if err := runCmd(ctx, cmd, nil, nil, "init"); err != nil {
		return err
	}
	return touch(filepath.Join(p.dir, pruneStampName))
}

// writeExcludes keeps the private exclude file equal to the default list.
func (p repo) writeExcludes() error {
	var want bytes.Buffer
	for _, e := range defaultExcludes {
		want.WriteString(e + "\n")
	}
	path := filepath.Join(p.dir, excludeFile)
	if have, err := os.ReadFile(path); err == nil && bytes.Equal(have, want.Bytes()) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), dirMode); err != nil {
		return err
	}
	return os.WriteFile(path, want.Bytes(), fileMode)
}

// updateIndex makes the private index hold exactly the non-ignored, non-excluded regular
// files and symlinks of the tree within the size cap. Unchanged files keep their index entry, so
// git does not hash them again.
func (s *Store) updateIndex(ctx context.Context, p repo) error {
	listed, err := p.output(ctx, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return err
	}
	ignored, err := p.output(ctx, "ls-files", "-z", "--cached", "--ignored", "--exclude-standard")
	if err != nil {
		return err
	}
	drop := map[string]bool{}
	for _, path := range splitZ(ignored) {
		drop[path] = true
	}
	var keep, remove bytes.Buffer
	kept := 0
	seen := map[string]bool{}
	for _, path := range splitZ(listed) {
		if seen[path] {
			continue
		}
		seen[path] = true
		if !drop[path] && !excludedFile(path) && s.wanted(filepath.Join(p.root, path)) {
			kept++
			keep.WriteString(path + "\x00")
		} else {
			remove.WriteString(path + "\x00")
		}
	}
	if limit := s.maxFiles(); kept > limit {
		return fmt.Errorf("%w: more than %d files to snapshot in %s; ignore generated directories in .gitignore", ErrTooManyFiles, limit, p.root)
	}
	if remove.Len() > 0 {
		if err := p.run(ctx, remove.Bytes(), nil, "update-index", "-z", "--force-remove", "--stdin"); err != nil {
			return err
		}
	}
	if keep.Len() == 0 {
		return nil
	}
	return p.run(ctx, keep.Bytes(), nil, "update-index", "-z", "--add", "--remove", "--replace", "--stdin")
}

// wanted keeps symlinks and regular files up to the size cap; directories are nested
// repositories, which are not snapshotted.
func (s *Store) wanted(path string) bool {
	fi, err := os.Lstat(path)
	if err != nil {
		return false
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return true
	}
	return fi.Mode().IsRegular() && fi.Size() <= s.maxFileSize()
}

func (s *Store) maxFiles() int {
	if s.MaxFiles > 0 {
		return s.MaxFiles
	}
	return DefaultMaxFiles
}

func (s *Store) maxFileSize() int64 {
	if s.MaxFileSize > 0 {
		return s.MaxFileSize
	}
	return DefaultMaxFileSize
}

func splitZ(b []byte) []string {
	var out []string
	for _, part := range bytes.Split(b, []byte{0}) {
		if len(part) > 0 {
			out = append(out, string(part))
		}
	}
	return out
}

func touch(path string) error {
	now := time.Now()
	if err := os.Chtimes(path, now, now); err == nil {
		return nil
	}
	return os.WriteFile(path, nil, fileMode)
}
