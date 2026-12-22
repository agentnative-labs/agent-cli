package agent

import (
	"context"
	"fmt"
	"strings"
	"time"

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

// finishReview moves the baseline to the tree a reviewer subagent received in full, from
// the baseline it diffed against; a failed, partial or non-reviewer run moves nothing.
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
