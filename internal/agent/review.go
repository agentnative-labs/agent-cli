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
	notOpenedWarning     = "reviewer %s did not open %d of %d changed files: %s; they stay unreviewed"
	noChangesCallWarning = "reviewer %s never called %s; the review baseline stays where it was"
	advanceFailedWarning = "reviewer %s finished, but the review baseline could not be moved: %v"
	baselineMovedWarning = "reviewer %s: the review baseline changed during the review (another reviewer or /reviewed), so this review did not move it; the next review lists what is still unreviewed"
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

// trackReviews opens a top-level run in the store, which takes the start tree and accepts
// changes made outside agent runs. Any failure turns tracking off for the process with one
// warning, so a project git cannot snapshot does not slow down or interrupt every run.
func (r *run) trackReviews(ctx context.Context) {
	c := reviewTracker(r.Tools)
	if c == nil {
		return
	}
	if c.Store.Disabled() != nil {
		// Still marked, or a later run of another process would accept this one's edits.
		if ctx.Err() == nil {
			c.Store.MarkPending(c.Root)
		}
		return
	}
	tracked, err := c.Store.BeginRun(ctx, c.Root)
	if err != nil {
		r.stopTracking(ctx, c, err)
		return
	}
	r.tracked = tracked
}

// endReviews closes what trackReviews opened, also after a cancelled run, whose changes
// must stay marked as unreviewed. Running out of cancelledEndTimeout is no failure of the
// project: the marker stays set and tracking stays on.
func (r *run) endReviews(ctx context.Context) {
	c := reviewTracker(r.Tools)
	if c == nil {
		return
	}
	// One deadline for unpinning and ending, so a cancelled run waits for it only once.
	ctx, cancel := closingContext(ctx)
	defer cancel()
	c.Forget(ctx, r.id)
	if r.tracked == nil {
		return
	}
	// Tracking went off during the run: without this the hold would last as long as the process.
	if c.Store.Disabled() != nil {
		r.tracked.Release()
		return
	}
	if err := c.Store.EndRun(ctx, r.tracked); err != nil {
		r.stopTracking(ctx, c, err)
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

// finishReview moves the baseline to what a reviewer subagent opened, from the baseline it
// diffed against; the files it did not open stay unreviewed. A failed or non-reviewer run
// moves nothing.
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
	// baseline moved, so the gate's next check sees the new one.
	if ok {
		defer r.gate.reviewed()
	}
	if c.Store.Disabled() != nil {
		return
	}
	if !ok {
		r.emit(Event{Kind: EventWarning, Text: fmt.Sprintf(noChangesCallWarning, def.Name, tool.ChangesName)})
		return
	}
	moved, err := advanceReviewed(context.WithoutCancel(ctx), c, rev)
	if err != nil {
		r.emit(Event{Kind: EventWarning, Text: fmt.Sprintf(advanceFailedWarning, def.Name, err)})
		return
	}
	// A review that found no changes has nothing to lose.
	if !moved && rev.Changed > 0 {
		r.emit(Event{Kind: EventWarning, Text: fmt.Sprintf(baselineMovedWarning, def.Name)})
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

// advanceReviewed moves the baseline to the reviewed tree with the unopened files held back.
// moved is false when the baseline left the one the review diffed from for a different tree.
func advanceReviewed(ctx context.Context, c *tool.Changes, rev tool.Review) (moved bool, err error) {
	tree, err := c.Store.Mix(ctx, c.Root, rev.From, rev.Tree, rev.Unopened)
	if err != nil {
		return false, err
	}
	moved, err = c.Store.AdvanceBaseline(ctx, c.Root, rev.From, tree)
	if err != nil || moved {
		return moved, err
	}
	// A parallel review of the same files may have set this very tree already.
	current, ok, err := c.Store.Baseline(ctx, c.Root)
	return ok && current == tree, err
}

func listPaths(paths []string, limit int) string {
	if len(paths) <= limit {
		return strings.Join(paths, ", ")
	}
	return strings.Join(paths[:limit], ", ") + fmt.Sprintf(moreUnreviewed, len(paths)-limit)
}
