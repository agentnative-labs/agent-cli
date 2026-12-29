package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"github.com/agentnative-labs/agent-cli/internal/snapshot"
)

const (
	// changesMaxOutput is the bash output cap: a full diff larger than that is not shown at once.
	changesMaxOutput = bashMaxOutput

	changesDescription = "List the project changes since this run started or its last review, with the unified diff when it fits. " +
		"Without arguments it lists all changed files; when the diff is too large it says so, then open each listed file: call this tool again with path, or read the file. " +
		"Files you do not open are listed again in the next review of this run. " +
		"Every call in one run uses the same snapshot of the project."
	changesPathDescription = "A changed file as listed, relative to the project root; returns its diff."

	changesHeader    = "Changes since this run started or its last review (%d files):\n"
	changesNone      = "No changes since this run started or its last review. Changes made before the run started are not covered; read the files directly if you were asked to review them."
	changesNoScope   = "No changes to show: changes are tracked per agent run, and this run has no review scope. Changes made before it started are not covered; read the files directly."
	changesTooLarge  = "\nThe diff is too large to show at once; call changes with path for each file above, or read the file."
	changesUnchanged = "%s has not changed since this run started or its last review."
	// changesMaxListed caps the listing; files past it stay unreviewed until a later review lists them.
	changesMaxListed = 300

	changesCut        = "\n[the diff of %s is longer than %d bytes and was cut; read the file for the rest]"
	changesMoreFiles  = "\nOnly the first %d files are listed, %d more are not. Open each listed file: call changes with path for it, or read the file. The rest are listed in the next review round once these are reviewed.\n"
	changesOff        = "review tracking is off: %v"
	changesFailed     = "cannot list the changes: %v"
	changesLine       = "%s %s\n"
	changesRenameLine = "%s %s -> %s\n"

	// fromPinPrefix keeps the pin of the tree a run diffs from apart from the pin of its
	// snapshot, which is named by the bare run id.
	fromPinPrefix = "from-"
)

// Changes shows a run the difference between the base of its review scope and one snapshot
// taken at the run's first call. One value is shared by every registry of a process, so the
// agent package can bind the scopes and read what each run opened.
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
	mu sync.Mutex
	// scope is nil for a run that was never bound; it has nothing to compare with.
	scope      *ReviewScope
	from, tree string
	pinned     bool
	changes    []snapshot.Change
	// opened holds slash separated paths relative to the root, also of files that did not change.
	opened map[string]bool
	// listed is how many of changes a listing returned to the run named; zero until one was returned.
	listed int
	full   bool
}

// Review is what one run reviewed: the tree it diffed to and which of the changed files it did
// not open.
type Review struct {
	Tree string
	// Changed counts the changed files, the unopened ones included.
	Changed  int
	Unopened []snapshot.Change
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
	if rev.scope == nil {
		return Result{Text: changesNoScope}
	}
	if rev.tree == "" {
		if err := c.start(ctx, rev, call.RunID); err != nil {
			return errorf(changesFailed, err)
		}
	}
	switch {
	case len(rev.changes) == 0:
		return Result{Text: changesNone}
	case a.Path != "":
		return c.file(ctx, rev, a.Path)
	}
	return c.list(ctx, rev)
}

// Bind makes the run's changes calls diff against scope, until Forget.
func (c *Changes) Bind(runID string, scope *ReviewScope) {
	rev := c.review(runID)
	rev.mu.Lock()
	defer rev.mu.Unlock()
	rev.scope = scope
}

// review returns the run's state; a call outside a run gets a fresh one that is not kept.
func (c *Changes) review(runID string) *review {
	if runID == "" {
		return &review{opened: map[string]bool{}}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.runs == nil {
		c.runs = map[string]*review{}
	}
	rev, ok := c.runs[runID]
	if !ok {
		rev = &review{opened: map[string]bool{}}
		c.runs[runID] = rev
	}
	return rev
}

// start takes the run's snapshot and compares it with the scope's base; both trees are pinned.
func (c *Changes) start(ctx context.Context, rev *review, runID string) error {
	var from string
	// Set before pinning: a pin that fails as ctx ends may already have written its ref.
	rev.pinned = true
	// Inside Advance, so that a parallel review cannot move the base's own pin away first.
	err := rev.scope.Advance(func(base string) (string, error) {
		from = base
		return base, c.Store.Pin(ctx, c.Root, fromPinPrefix+runID, base)
	})
	if err != nil {
		return err
	}
	tree, err := c.Store.Take(ctx, c.Root)
	if err != nil {
		return err
	}
	if err := c.Store.Pin(ctx, c.Root, runID, tree); err != nil {
		return err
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
		fmt.Fprintf(&b, changesMoreFiles, listed, len(rev.changes)-listed)
		rev.listed = listed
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
	rev.listed = listed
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
	for _, ch := range rev.changes {
		if ch.Path != path && ch.OldPath != path {
			continue
		}
		patch, complete, err := c.Store.Patch(ctx, c.Root, rev.from, rev.tree, changesMaxOutput, ch.Paths()...)
		if err != nil {
			return errorf(changesFailed, err)
		}
		rev.opened[ch.Path] = true
		if !complete {
			return Result{Text: patch + fmt.Sprintf(changesCut, ch.Path, changesMaxOutput)}
		}
		return Result{Text: patch}
	}
	return Result{Text: fmt.Sprintf(changesUnchanged, path)}
}

// RecordRead notes that the run read the file named by the read call's args, before or after
// its first changes call. cwd is the run's working directory.
func (c *Changes) RecordRead(runID, cwd string, args json.RawMessage) {
	var a readArgs
	if json.Unmarshal(args, &a) != nil {
		return
	}
	// Root has its symlinks resolved and cwd may not. The last element stays as it is,
	// because a snapshot holds a symlink itself, not its target.
	path := resolvePath(cwd, a.Path)
	path, err := filepath.Rel(realPath(c.Root), filepath.Join(realPath(filepath.Dir(path)), filepath.Base(path)))
	if err != nil {
		return
	}
	rev := c.review(runID)
	rev.mu.Lock()
	defer rev.mu.Unlock()
	rev.opened[filepath.ToSlash(path)] = true
}

func realPath(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return path
}

// Reviewed reports what the run opened; ok is false when it never called changes.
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
	r := Review{Tree: rev.tree, Changed: len(rev.changes)}
	for i, ch := range rev.changes {
		// The listing is all there is to see of a deleted file.
		deleted := ch.Status == snapshot.StatusDeleted && i < rev.listed
		if !rev.full && !deleted && !rev.opened[ch.Path] {
			r.Unopened = append(r.Unopened, ch)
		}
	}
	return r, true
}

// Forget drops the run's state and releases its pinned trees. ctx bounds the wait for the
// store; a pin left behind keeps its tree stored until the daily prune finds it stale.
func (c *Changes) Forget(ctx context.Context, runID string) {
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
		_ = c.Store.Unpin(ctx, c.Root, runID)
		_ = c.Store.Unpin(ctx, c.Root, fromPinPrefix+runID)
	}
}
