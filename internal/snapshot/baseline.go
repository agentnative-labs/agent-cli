package snapshot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	// baselineRef holds the tree last reviewed; as a ref it keeps the tree's objects reachable.
	baselineRef = "refs/agentcli/baseline"
	// pinRefPrefix holds trees in use by a running reviewer, so a prune cannot remove them.
	pinRefPrefix = "refs/agentcli/pins/"

	pruneStampName = "pruned"
	pruneInterval  = 24 * time.Hour
	// pruneExpire is git's default grace period for unreachable objects.
	pruneExpire = "2.weeks.ago"
	// verifyNotFound is git rev-parse --verify --quiet's exit code for a missing ref.
	verifyNotFound = 1
)

// Baseline returns the project's last reviewed tree; ok is false when none was set.
func (s *Store) Baseline(ctx context.Context, root string) (tree string, ok bool, err error) {
	err = s.with(ctx, root, false, func(ctx context.Context, p repo, exists bool) error {
		if !exists {
			return nil
		}
		tree, ok, err = p.readRef(ctx, baselineRef)
		return err
	})
	return tree, ok, err
}

// SetBaseline makes tree the project's last reviewed tree.
func (s *Store) SetBaseline(ctx context.Context, root, tree string) error {
	return s.with(ctx, root, true, func(ctx context.Context, p repo, _ bool) error {
		return p.setBaseline(ctx, tree)
	})
}

func (p repo) setBaseline(ctx context.Context, tree string) error {
	return p.run(ctx, nil, nil, "update-ref", baselineRef, tree)
}

// AdvanceBaseline moves the baseline to tree only while it still equals expected, so two
// reviewers finishing in any order cannot move it backwards. It reports whether it moved.
func (s *Store) AdvanceBaseline(ctx context.Context, root, expected, tree string) (moved bool, err error) {
	err = s.with(ctx, root, true, func(ctx context.Context, p repo, _ bool) error {
		current, ok, err := p.readRef(ctx, baselineRef)
		if err != nil || !ok || current != expected {
			return err
		}
		if err := p.run(ctx, nil, nil, "update-ref", baselineRef, tree, expected); err != nil {
			return err
		}
		moved = true
		return nil
	})
	return moved, err
}

// Pin keeps tree reachable under name until Unpin; name must be a valid ref component.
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

func (p repo) readRef(ctx context.Context, ref string) (string, bool, error) {
	out, err := p.output(ctx, "rev-parse", "--verify", "--quiet", ref)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == verifyNotFound {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return string(bytes.TrimSpace(out)), true, nil
}

// pruneDaily removes unreachable objects older than git's default expiry, at most once a
// day. Refs and the private index are reachable, so the baseline and pins survive. A
// failure only means the store stays larger until the next attempt.
func (p repo) pruneDaily(ctx context.Context) {
	stamp := filepath.Join(p.dir, pruneStampName)
	if fi, err := os.Stat(stamp); err == nil && time.Since(fi.ModTime()) < pruneInterval {
		return
	}
	if touch(stamp) != nil {
		return
	}
	_ = p.run(ctx, nil, nil, "prune", "--expire="+pruneExpire)
}
