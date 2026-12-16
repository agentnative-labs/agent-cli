package tool

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const defaultFileMode fs.FileMode = 0o644

// resolvePath makes p absolute against the session cwd, never the process cwd.
func resolvePath(cwd, p string) string {
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Join(cwd, p)
}

// checkRegular refuses non-regular files: opening a FIFO blocks and /dev/tty steals input, ignoring the context.
func checkRegular(path, name string, missingOK bool) error {
	fi, err := os.Stat(path)
	switch {
	case missingOK && errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return err
	case fi.IsDir():
		return fmt.Errorf("%s is a directory", name)
	case !fi.Mode().IsRegular():
		return fmt.Errorf("%s is not a regular file", name)
	}
	return nil
}

var fileLocks sync.Map // canonical path -> *sync.Mutex

// lockPath serialises read-modify-write cycles on one file across all agents in the process.
func lockPath(abs string) (unlock func()) {
	m, _ := fileLocks.LoadOrStore(canonicalKey(abs), &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// canonicalKey evaluates symlinks on the nearest existing ancestor and case-folds,
// because the default macOS filesystem is case-insensitive.
func canonicalKey(abs string) string {
	existing, rest := abs, ""
	for {
		if real, err := filepath.EvalSymlinks(existing); err == nil {
			return strings.ToLower(filepath.Join(real, rest))
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			return strings.ToLower(abs)
		}
		rest = filepath.Join(filepath.Base(existing), rest)
		existing = parent
	}
}

// createTemp opens the temp file writeAtomic renames over path, which must already be symlink-resolved.
func createTemp(path string) (*os.File, error) {
	return os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
}

// writeAtomic replaces path through a temp file in the same directory so readers
// never see a partial file. An existing file keeps its mode; a symlink is written through.
func writeAtomic(path string, data []byte) error {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	mode := defaultFileMode
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	tmp, err := createTemp(path)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
