package snapshot

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// pinRefPrefix holds trees in use by a live run, so a prune cannot remove their objects.
	pinRefPrefix = "refs/agentcli/pins/"

	pruneStampName = "pruned"
	pruneInterval  = 24 * time.Hour
	// pruneExpire is git's default grace period for unreachable objects; stalePinAge is the
	// same period for pins and must change with it.
	pruneExpire = "2.weeks.ago"
	stalePinAge = 14 * 24 * time.Hour

	// Left in stores by earlier versions, which kept review state between runs. The ref would
	// keep old objects reachable forever.
	legacyBaselineRef = "refs/agentcli/baseline"
	legacyPendingFile = "pending"
	legacyRunsFile    = "runs"
)

// Pin keeps tree reachable under name until Unpin, replacing what name held; name must be a
// valid ref component.
func (s *Store) Pin(ctx context.Context, root, name, tree string) error {
	if !validPinName(name) {
		return fmt.Errorf("invalid pin name %q", name)
	}
	return s.with(ctx, root, true, func(ctx context.Context, p repo, _ bool) error {
		return p.run(ctx, nil, nil, "update-ref", pinRefPrefix+name, tree)
	})
}

// Unpin releases a tree pinned under name; a missing pin is not an error.
func (s *Store) Unpin(ctx context.Context, root, name string) error {
	if !validPinName(name) {
		return fmt.Errorf("invalid pin name %q", name)
	}
	return s.with(ctx, root, false, func(ctx context.Context, p repo, exists bool) error {
		if !exists {
			return nil
		}
		return p.run(ctx, nil, nil, "update-ref", "-d", pinRefPrefix+name)
	})
}

func validPinName(name string) bool {
	return name != "" && !strings.ContainsFunc(name, func(r rune) bool {
		ok := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_'
		return !ok
	})
}

// pruneDaily removes unreachable objects older than git's default expiry, at most once a
// day. Refs and the private index are reachable, so trees with a live pin survive. A failure only
// means the store stays larger until the next attempt.
func (p repo) pruneDaily(ctx context.Context) {
	stamp := filepath.Join(p.dir, pruneStampName)
	if fi, err := os.Stat(stamp); err == nil && time.Since(fi.ModTime()) < pruneInterval {
		return
	}
	if touch(stamp) != nil {
		return
	}
	p.removeLegacyState(ctx)
	p.removeStalePins()
	_ = p.run(ctx, nil, nil, "prune", "--expire="+pruneExpire)
}

// removeStalePins drops pins that a killed process or a cancelled run left behind, which would
// keep copies of project files reachable forever. Nothing packs refs in this store (gc.auto=0),
// so every pin is a loose file and its modification time is the pin's age.
func (p repo) removeStalePins() {
	dir := filepath.Join(p.dir, pinRefPrefix)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if fi, err := e.Info(); err == nil && time.Since(fi.ModTime()) > stalePinAge {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

func (p repo) removeLegacyState(ctx context.Context) {
	_ = p.run(ctx, nil, nil, "update-ref", "-d", legacyBaselineRef)
	for _, name := range []string{legacyPendingFile, legacyRunsFile} {
		_ = os.Remove(filepath.Join(p.dir, name))
	}
}
