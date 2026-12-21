package agent

import (
	"context"
	"fmt"
	"strings"

	"github.com/semiherdogan/agent-cli/internal/snapshot"
	"github.com/semiherdogan/agent-cli/internal/tool"
)

const (
	trackingOffWarning   = "review tracking is off for this process: %v"
	notReviewedWarning   = "reviewer %s did not receive the diff of %s; the review baseline stays where it was"
	noChangesCallWarning = "reviewer %s never called %s; the review baseline stays where it was"
	advanceFailedWarning = "reviewer %s finished, but the review baseline could not be moved: %v"
	// maxListedUnreviewed bounds the file names in a warning; the rest are counted.
	maxListedUnreviewed = 10
	moreUnreviewed      = " and %d more"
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

// ensureBaseline gives the project a review baseline when it has none: the tree as it is
// now, before the run changes anything.
func ensureBaseline(ctx context.Context, store *snapshot.Store, root string) error {
	if _, ok, err := store.Baseline(ctx, root); err != nil || ok {
		return err
	}
	tree, err := store.Take(ctx, root)
	if err != nil {
		return err
	}
	return store.SetBaseline(ctx, root, tree)
}

// trackReviews ensures the baseline at the start of a top-level run. Any failure turns
// tracking off for the process with one warning, so a project git cannot snapshot does
// not slow down or interrupt every run.
func (r *run) trackReviews(ctx context.Context) {
	c := reviewTracker(r.Tools)
	if c == nil || c.Store.Disabled() != nil {
		return
	}
	if err := ensureBaseline(ctx, c.Store, c.Root); err != nil {
		r.stopTracking(ctx, c, err)
	}
}

// stopTracking turns tracking off for the process after a snapshot error, warning once.
func (r *run) stopTracking(ctx context.Context, c *tool.Changes, err error) {
	// A cancelled run says nothing about the project.
	if ctx.Err() != nil {
		return
	}
	if c.Store.Disable(err) {
		r.emit(Event{Kind: EventWarning, Text: fmt.Sprintf(trackingOffWarning, err)})
	}
}

func forgetReview(reg *tool.Registry, runID string) {
	if c := reviewTracker(reg); c != nil {
		c.Forget(runID)
	}
}

// finishReview moves the baseline to the tree a reviewer subagent received in full, from
// the baseline it diffed against; a failed, partial or non-reviewer run moves nothing.
func (r *run) finishReview(ctx context.Context, def Definition, runID string, runErr error) {
	c := reviewTracker(r.Tools)
	if c == nil {
		return
	}
	defer c.Forget(runID)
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
	switch {
	case !ok:
		r.emit(Event{Kind: EventWarning, Text: fmt.Sprintf(noChangesCallWarning, def.Name, tool.ChangesName)})
	case !rev.Complete:
		r.emit(Event{Kind: EventWarning, Text: fmt.Sprintf(notReviewedWarning, def.Name, listPaths(rev.Missing))})
	default:
		if _, err := c.Store.AdvanceBaseline(context.WithoutCancel(ctx), c.Root, rev.From, rev.Tree); err != nil {
			r.emit(Event{Kind: EventWarning, Text: fmt.Sprintf(advanceFailedWarning, def.Name, err)})
		}
	}
}

func listPaths(paths []string) string {
	if len(paths) <= maxListedUnreviewed {
		return strings.Join(paths, ", ")
	}
	return strings.Join(paths[:maxListedUnreviewed], ", ") + fmt.Sprintf(moreUnreviewed, len(paths)-maxListedUnreviewed)
}
