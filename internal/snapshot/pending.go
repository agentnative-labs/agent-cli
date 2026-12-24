package snapshot

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

const (
	// pendingName is the marker file that says an agent run may have left changes no reviewer
	// has received. It is set for the whole run, so a killed run leaves it behind.
	pendingName = "pending"
	// runsFileName is the file every live top-level run holds a shared flock on. The kernel
	// drops the flock of a dead process, so a killed run never counts as live.
	runsFileName = "runs"
)

// Run is a top-level run's hold on its project, from BeginRun to EndRun or Release.
type Run struct {
	// Tree is the snapshot the run started from.
	Tree string

	root string
	live *os.File
}

// Release ends the hold and leaves the marker as it is. Later calls do nothing.
func (r *Run) Release() {
	if r.live != nil {
		unlockFile(r.live)
		r.live = nil
	}
}

// BeginRun snapshots the tree a top-level run starts from and marks the project pending.
// Without a marker everything changed since the baseline was made outside agent runs, so
// the baseline moves to the snapshot. One lock covers it all: another process can neither
// start a run nor move the baseline between the snapshot and the decision.
func (s *Store) BeginRun(ctx context.Context, root string) (*Run, error) {
	r := &Run{root: root}
	err := s.with(ctx, root, true, func(ctx context.Context, p repo, _ bool) error {
		var err error
		if r.Tree, err = s.take(ctx, p); err != nil {
			return err
		}
		base, ok, err := p.readRef(ctx, baselineRef)
		if err != nil {
			return err
		}
		pending, err := p.pending()
		if err != nil {
			return err
		}
		if !ok || !pending && base != r.Tree {
			if err := p.setBaseline(ctx, r.Tree); err != nil {
				return err
			}
		}
		if r.live, err = p.lockRuns(syscall.LOCK_SH); err != nil {
			return err
		}
		return p.setPending()
	})
	if err == nil {
		return r, nil
	}
	r.Release()
	// The run goes on untracked, so a later run must not take its work for outside changes.
	// A cancelled run changes nothing.
	if ctx.Err() == nil {
		s.MarkPending(root)
	}
	return nil, err
}

// EndRun ends r's hold, also on an error. It clears the marker when nothing differs from the
// baseline and no other run is live, and otherwise makes sure the marker is set.
func (s *Store) EndRun(ctx context.Context, r *Run) error {
	defer r.Release()
	return s.with(ctx, r.root, true, func(ctx context.Context, p repo, _ bool) error {
		tree, err := s.take(ctx, p)
		if err != nil {
			return err
		}
		base, ok, err := p.readRef(ctx, baselineRef)
		if err != nil {
			return err
		}
		r.Release()
		clean := ok && base == tree
		// Trees can differ only in excluded files, which the diff leaves out.
		if ok && !clean {
			changes, err := p.diff(ctx, base, tree)
			if err != nil {
				return err
			}
			clean = len(changes) == 0
		}
		if clean {
			return p.clearPendingWhenIdle()
		}
		return p.setPending()
	})
}

// Accept makes the current tree the baseline, since the user accepts every change, and
// clears the marker unless a run is live. It returns how many files had changed.
func (s *Store) Accept(ctx context.Context, root string) (files int, err error) {
	err = s.with(ctx, root, true, func(ctx context.Context, p repo, _ bool) error {
		tree, err := s.take(ctx, p)
		if err != nil {
			return err
		}
		base, ok, err := p.readRef(ctx, baselineRef)
		if err != nil {
			return err
		}
		if ok {
			changes, err := p.diff(ctx, base, tree)
			if err != nil {
				return err
			}
			files = len(changes)
		}
		if err := p.setBaseline(ctx, tree); err != nil {
			return err
		}
		return p.clearPendingWhenIdle()
	})
	return files, err
}

// MarkPending sets the marker without the store lock or git, best effort, for a run that
// goes on untracked.
func (s *Store) MarkPending(root string) {
	if !filepath.IsAbs(s.StateDir) {
		return
	}
	p := repo{dir: s.Dir(root)}
	if os.MkdirAll(p.dir, dirMode) == nil {
		_ = p.setPending()
	}
}

func (p repo) pendingFile() string { return filepath.Join(p.dir, pendingName) }

func (p repo) pending() (bool, error) {
	_, err := os.Stat(p.pendingFile())
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func (p repo) setPending() error {
	return os.WriteFile(p.pendingFile(), nil, fileMode)
}

// clearPendingWhenIdle removes the marker unless a run is live. Only call it under the
// store lock: then no run can start between the probe and the removal.
func (p repo) clearPendingWhenIdle() error {
	f, err := p.lockRuns(syscall.LOCK_EX)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return nil
	}
	if err != nil {
		return err
	}
	defer unlockFile(f)
	if err := os.Remove(p.pendingFile()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// lockRuns takes a flock of the given mode on the runs file without waiting. Each call opens
// the file anew, because flock belongs to the open file: runs of one process count separately.
func (p repo) lockRuns(mode int) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(p.dir, runsFileName), os.O_CREATE|os.O_RDWR, lockFileMode)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), mode|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

// unlockFile unlocks before closing: a child being forked right now may still share the open
// file, and closing alone would leave the flock to it.
func unlockFile(f *os.File) {
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	_ = f.Close()
}
