package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"github.com/semiherdogan/agent-cli/internal/snapshot"
)

const (
	// changesMaxOutput is the bash output cap: a full diff larger than that is not shown at once.
	changesMaxOutput = bashMaxOutput

	changesDescription = "List the project changes not reviewed yet: every file changed since the last completed review, with the unified diff when it fits. " +
		"Without arguments it lists all changed files; when the diff is too large it says so, then call it again with path for each listed file. " +
		"Every call in one run uses the same snapshot of the project."
	changesPathDescription = "A changed file as listed, relative to the project root; returns its diff."

	changesHeader    = "Changes since the last review (%d files):\n"
	changesNone      = "No changes since the last review."
	changesNewBase   = "No changes since the baseline was created: review tracking for this project started just now."
	changesTooLarge  = "\nThe diff is too large to show at once; call changes with path for each file above."
	changesUnchanged = "%s has not changed since the last review."
	// changesMaxListed caps the listing; a run never receives a file past it.
	changesMaxListed = 300

	changesCut        = "\n[the diff of %s is longer than %d bytes and was cut: it is too large to review through changes, so it does not count as reviewed; the user can accept it with /reviewed after reviewing it another way]"
	changesMoreFiles  = "and %d more files; too many changes to review through `changes`, review them another way and run /reviewed\n"
	changesOff        = "review tracking is off: %v"
	changesFailed     = "cannot list the changes: %v"
	changesLine       = "%s %s\n"
	changesRenameLine = "%s %s -> %s\n"
)

// Changes shows a run the difference between the project's review baseline and one
// snapshot taken at the run's first call. One value is shared by every registry of a
// process, so the agent package can read what each run received.
type Changes struct {
	Store *snapshot.Store
	// Root is the project root the snapshots cover.
	Root string
	// maxListed overrides changesMaxListed in tests; zero means the constant.
	maxListed int

	mu   sync.Mutex
	runs map[string]*review
}

type review struct {
	mu         sync.Mutex
	from, tree string
	created    bool
	pinned     bool
	changes    []snapshot.Change
	received   map[string]bool
	full       bool
}

// Review is what changes showed one run: the baseline it diffed from, the tree it diffed
// to, and whether the run received the diff of every changed file.
type Review struct {
	From, Tree string
	Complete   bool
	// Missing lists the changed paths whose diff the run did not receive.
	Missing []string
}

func (*Changes) Name() string        { return ChangesName }
func (*Changes) Description() string { return changesDescription }

func (*Changes) Schema() Schema {
	return Schema{Properties: map[string]Property{ArgPath: {Type: TypeString, Description: changesPathDescription}}}
}

func (c *Changes) Run(ctx context.Context, call Call) Result {
	var a struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(call.Args, &a); err != nil {
		return errorf("invalid arguments: %v", err)
	}
	if err := c.Store.Disabled(); err != nil {
		return errorf(changesOff, err)
	}
	rev := c.review(call.RunID)
	rev.mu.Lock()
	defer rev.mu.Unlock()
	if rev.tree == "" {
		if err := c.start(ctx, rev, call.RunID); err != nil {
			return errorf(changesFailed, err)
		}
	}
	switch {
	case rev.created:
		return Result{Text: changesNewBase}
	case len(rev.changes) == 0:
		return Result{Text: changesNone}
	case a.Path != "":
		return c.file(ctx, rev, a.Path)
	}
	return c.list(ctx, rev)
}

// review returns the run's state; a call outside a run gets a fresh one that is not kept.
func (c *Changes) review(runID string) *review {
	if runID == "" {
		return &review{received: map[string]bool{}}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.runs == nil {
		c.runs = map[string]*review{}
	}
	rev, ok := c.runs[runID]
	if !ok {
		rev = &review{received: map[string]bool{}}
		c.runs[runID] = rev
	}
	return rev
}

// start takes the run's snapshot and pins it; a project without a baseline gets this one.
func (c *Changes) start(ctx context.Context, rev *review, runID string) error {
	from, ok, err := c.Store.Baseline(ctx, c.Root)
	if err != nil {
		return err
	}
	tree, err := c.Store.Take(ctx, c.Root)
	if err != nil {
		return err
	}
	if !ok {
		if err := c.Store.SetBaseline(ctx, c.Root, tree); err != nil {
			return err
		}
		from, rev.created = tree, true
	}
	if runID != "" {
		if err := c.Store.Pin(ctx, c.Root, runID, tree); err != nil {
			return err
		}
		rev.pinned = true
	}
	changes, err := c.Store.Diff(ctx, c.Root, from, tree)
	if err != nil {
		return err
	}
	rev.from, rev.tree, rev.changes = from, tree, changes
	return nil
}

func (c *Changes) listCap() int {
	if c.maxListed > 0 {
		return c.maxListed
	}
	return changesMaxListed
}

// list names the changed files up to the cap and adds the whole diff when everything fits.
func (c *Changes) list(ctx context.Context, rev *review) Result {
	var b strings.Builder
	fmt.Fprintf(&b, changesHeader, len(rev.changes))
	listed := min(len(rev.changes), c.listCap())
	for _, ch := range rev.changes[:listed] {
		if ch.OldPath != "" {
			fmt.Fprintf(&b, changesRenameLine, ch.Status, ch.OldPath, ch.Path)
		} else {
			fmt.Fprintf(&b, changesLine, ch.Status, ch.Path)
		}
	}
	if listed < len(rev.changes) {
		fmt.Fprintf(&b, changesMoreFiles, len(rev.changes)-listed)
		return Result{Text: b.String()}
	}
	if room := changesMaxOutput - b.Len() - 1; room > 0 {
		patch, complete, err := c.Store.Patch(ctx, c.Root, rev.from, rev.tree, room)
		if err != nil {
			return errorf(changesFailed, err)
		}
		if complete {
			rev.full = true
			return Result{Text: b.String() + "\n" + patch}
		}
	}
	return Result{Text: b.String() + changesTooLarge}
}

// file returns one file's diff; a rename is diffed with its old path so it shows as one.
func (c *Changes) file(ctx context.Context, rev *review, path string) Result {
	if filepath.IsAbs(path) {
		if rel, err := filepath.Rel(c.Root, path); err == nil {
			path = rel
		}
	}
	path = filepath.ToSlash(filepath.Clean(path))
	for i, ch := range rev.changes {
		if ch.Path != path && ch.OldPath != path {
			continue
		}
		patch, complete, err := c.Store.Patch(ctx, c.Root, rev.from, rev.tree, changesMaxOutput, ch.Paths()...)
		if err != nil {
			return errorf(changesFailed, err)
		}
		if !complete {
			return Result{Text: patch + fmt.Sprintf(changesCut, ch.Path, changesMaxOutput)}
		}
		// A file past the listing cap stays missing, so an overlong change list never completes.
		if i < c.listCap() {
			rev.received[ch.Path] = true
		}
		return Result{Text: patch}
	}
	return Result{Text: fmt.Sprintf(changesUnchanged, path)}
}

// Reviewed reports what the run received; ok is false when it never called changes.
func (c *Changes) Reviewed(runID string) (Review, bool) {
	c.mu.Lock()
	rev, ok := c.runs[runID]
	c.mu.Unlock()
	if !ok {
		return Review{}, false
	}
	rev.mu.Lock()
	defer rev.mu.Unlock()
	if rev.tree == "" {
		return Review{}, false
	}
	r := Review{From: rev.from, Tree: rev.tree}
	for _, ch := range rev.changes {
		if !rev.full && !rev.received[ch.Path] {
			r.Missing = append(r.Missing, ch.Path)
		}
	}
	r.Complete = len(r.Missing) == 0
	return r, true
}

// Forget drops the run's state and releases its pinned tree. It runs after the run, whose
// context may be cancelled, so it uses its own.
func (c *Changes) Forget(runID string) {
	c.mu.Lock()
	rev, ok := c.runs[runID]
	delete(c.runs, runID)
	c.mu.Unlock()
	if !ok {
		return
	}
	rev.mu.Lock()
	defer rev.mu.Unlock()
	if rev.pinned {
		_ = c.Store.Unpin(context.Background(), c.Root, runID)
	}
}
