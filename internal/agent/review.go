package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/tool"
)

const (
	trackingOffWarning   = "review tracking is off for this process: %v"
	notOpenedWarning     = "reviewer %s did not open %d of %d changed files: %s"
	noChangesCallWarning = "reviewer %s never called %s; the review base of this run stays where it was"
	advanceFailedWarning = "reviewer %s finished, but the review base of this run could not be moved: %v"
	// basePinPrefix keeps the pin of a run's review base apart from the pin of the snapshot
	// its own changes calls use, which is named by the bare run id.
	basePinPrefix = "base-"
	// maxListedUnreviewed bounds the file names in a warning; the rest are counted.
	maxListedUnreviewed = 10
	moreUnreviewed      = " and %d more"
	// maxListedUnopened is lower: the unopened warning is only a hint, the next review lists them all.
	maxListedUnopened = 3
	// cancelledEndTimeout bounds closing each cancelled run (a reviewer subagent and the top-level run get one each, about 4 s at worst), since the user may be waiting to quit.
	cancelledEndTimeout = 2 * time.Second
)

// reviewTracker is the process's changes tool, nil when the registry has none.
func reviewTracker(reg *tool.Registry) *tool.Changes {
	if reg == nil {
		return nil
	}
	t, _ := reg.Get(tool.ChangesName)
	c, _ := t.(*tool.Changes)
	if c == nil || c.Store == nil {
		return nil
	}
	return c
}

// trackReviews opens the review scope of a top-level run at the tree the run starts from. Any
// failure turns tracking off for the process with one warning, so a project git cannot
// snapshot does not slow down or interrupt every run.
func (r *run) trackReviews(ctx context.Context) {
	c := reviewTracker(r.Tools)
	if c == nil || c.Store.Disabled() != nil {
		return
	}
	pin := basePinPrefix + r.id
	tree, err := c.Store.Take(ctx, c.Root)
	if err == nil {
		// The start tree consists mostly of old objects, which a prune during the run would
		// remove once the run's edits replace them in the private index.
		err = c.Store.Pin(ctx, c.Root, pin, tree)
	}
	if err != nil {
		r.stopTracking(ctx, c, err)
		return
	}
	r.scope, r.basePin = tool.NewReviewScope(tree), pin
	c.Bind(r.id, r.scope)
}

// endReviews closes what trackReviews opened, also after a cancelled run. A pin left behind
// because the store was busy keeps its tree stored until the daily prune finds it stale.
func (r *run) endReviews(ctx context.Context) {
	c := reviewTracker(r.Tools)
	if c == nil {
		return
	}
	// One deadline for all pins, so a cancelled run waits for it only once.
	ctx, cancel := closingContext(ctx)
	defer cancel()
	c.Forget(ctx, r.id)
	if r.scope != nil {
		_ = c.Store.Unpin(ctx, c.Root, r.basePin)
	}
}

// closingContext is for the store work after a run, which must happen also when ctx is
// cancelled and then gets cancelledEndTimeout.
func closingContext(ctx context.Context) (context.Context, context.CancelFunc) {
	detached := context.WithoutCancel(ctx)
	if ctx.Err() == nil {
		return detached, func() {}
	}
	return context.WithTimeout(detached, cancelledEndTimeout)
}

// stopTracking turns tracking off for the process after a snapshot error, warning once.
func (r *run) stopTracking(ctx context.Context, c *tool.Changes, err error) {
	// A cancelled run, or a cancelled run's short end, says nothing about the project.
	if ctx.Err() != nil {
		return
	}
	if c.Store.Disable(err) {
		r.emit(Event{Kind: EventWarning, Text: fmt.Sprintf(trackingOffWarning, err)})
	}
}

// recordRead notes a reviewer's successful read, which counts as opening a changed file.
func (r *run) recordRead(name string, args json.RawMessage, res tool.Result) {
	if name != tool.ReadName || !r.Definition.Review || res.IsError {
		return
	}
	if c := reviewTracker(r.Tools); c != nil {
		c.RecordRead(r.id, r.Cwd, args)
	}
}

// finishReview moves the scope's base to what a reviewer subagent opened; the files it did not
// open stay as they are in the base. A failed or non-reviewer run moves nothing.
func (r *run) finishReview(ctx context.Context, def Definition, runID string, runErr error) {
	c := reviewTracker(r.Tools)
	if c == nil {
		return
	}
	defer func() {
		ctx, cancel := closingContext(ctx)
		defer cancel()
		c.Forget(ctx, runID)
	}()
	if !def.Review || runErr != nil {
		return
	}
	rev, ok := c.Reviewed(runID)
	// Only a run that finished and read the changes silences the gate. Counted after the
	// base moved, so the gate's next check sees the new one.
	if ok {
		defer r.gate.reviewed()
	}
	if c.Store.Disabled() != nil || r.scope == nil {
		return
	}
	if !ok {
		r.emit(Event{Kind: EventWarning, Text: fmt.Sprintf(noChangesCallWarning, def.Name, tool.ChangesName)})
		return
	}
	if err := r.advanceBase(context.WithoutCancel(ctx), c, rev); err != nil {
		r.emit(Event{Kind: EventWarning, Text: fmt.Sprintf(advanceFailedWarning, def.Name, err)})
		return
	}
	if n := len(rev.Unopened); n > 0 {
		paths := make([]string, n)
		for i, ch := range rev.Unopened {
			paths[i] = ch.Path
		}
		r.emit(Event{Kind: EventWarning, Text: fmt.Sprintf(notOpenedWarning, def.Name, n, rev.Changed, listPaths(paths, maxListedUnopened))})
	}
}

// advanceBase moves the base to the reviewed tree with the unopened files held back. It mixes
// from the current base and not from the one the reviewer diffed from, so what a parallel reviewer opened counts too.
func (r *run) advanceBase(ctx context.Context, c *tool.Changes, rev tool.Review) error {
	return r.scope.Advance(func(base string) (string, error) {
		tree, err := c.Store.Mix(ctx, c.Root, base, rev.Tree, rev.Unopened)
		if err != nil {
			return "", err
		}
		return tree, c.Store.Pin(ctx, c.Root, r.basePin, tree)
	})
}

func listPaths(paths []string, limit int) string {
	if len(paths) <= limit {
		return strings.Join(paths, ", ")
	}
	return strings.Join(paths[:limit], ", ") + fmt.Sprintf(moreUnreviewed, len(paths)-limit)
}
