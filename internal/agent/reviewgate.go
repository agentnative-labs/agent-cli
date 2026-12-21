package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/semiherdogan/agent-cli/internal/tool"
)

const (
	reviewNudge        = "Unreviewed changes in %d files: %s. Run a review agent (%s) on them before ending the turn."
	reviewWarning      = "Unreviewed changes in %d files: %s (%s). Review manually or run /reviewed to accept them."
	reviewNotRunReason = "review was not run"
	reviewersSep       = ", "
	reviewLimitText    = "review limit reached (%d per user message, limits.max_reviews); report the remaining findings to the user instead of reviewing again"
)

var errNoTracking = errors.New("review tracking is not available")

// reviewGate keeps code from ending an interactive turn unreviewed. It belongs to one
// top-level run and is shared with its subagents, which count the reviewer runs.
type reviewGate struct {
	changes   *tool.Changes
	reviewers []string
	// start is the tree when the run began; only changes made since then make the gate fire,
	// so the user's own edits between turns never do.
	start string

	mu sync.Mutex
	// started counts reviewer runs begun, so parallel calls cannot pass the cap.
	started int
	// reviews counts reviewer runs that finished.
	reviews int
	// nudged is set once the gate has asked for a review.
	nudged bool
}

// reviewed counts a finished reviewer run.
func (g *reviewGate) reviewed() {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.reviews++
}

// begin reserves a reviewer run; false means limit runs have already started.
func (g *reviewGate) begin(limit int) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.started >= limit {
		return false
	}
	g.started++
	return true
}

// startGate arms the gate for the chat's top-level run when snapshots work and the agent
// can call a reviewer; it takes the tree the run starts from.
func (r *run) startGate(ctx context.Context) {
	if !r.Interactive || r.ParentRunID != "" || !r.allowed[tool.AgentName] {
		return
	}
	c := reviewTracker(r.Tools)
	if c == nil || c.Store.Disabled() != nil {
		return
	}
	reviewers := r.reviewAgents()
	if len(reviewers) == 0 {
		return
	}
	tree, err := c.Store.Take(ctx, c.Root)
	if err != nil {
		r.stopTracking(ctx, c, err)
		return
	}
	// The nudge goes through the inbox, so a run without one gets a private inbox.
	if r.Inbox == nil {
		r.Inbox = &Inbox{}
	}
	r.gate = &reviewGate{changes: c, reviewers: reviewers, start: tree}
}

// reviewAgents are the callable agents whose review moves the baseline.
func (r *run) reviewAgents() []string {
	var out []string
	for _, name := range r.Definition.Callable {
		if r.Catalog.Agents[name].Review {
			out = append(out, name)
		}
	}
	return out
}

// endTurn is the final check before a turn ends: true closes the inbox and ends it, false
// means messages wait (the gate's nudge among them) and the turn goes on. On the last step
// nothing more can be answered, so the gate only warns there.
func (r *run) endTurn(ctx context.Context, last bool) bool {
	if (last || !r.Inbox.waiting()) && r.checkReviews(ctx, last) {
		return false
	}
	return r.Inbox.CloseIfEmpty()
}

// checkReviews runs the gate where the turn would end and reports whether it queued a
// nudge. The gate only guarantees one review: once a reviewer ran, corrections are the
// primary's call and the gate stays silent. Otherwise it warns about the unreviewed files.
func (r *run) checkReviews(ctx context.Context, last bool) bool {
	g := r.gate
	// Subagents share the gate only to count reviewer runs; it guards the top-level turn.
	if g == nil || r.ParentRunID != "" || ctx.Err() != nil || g.changes.Store.Disabled() != nil {
		return false
	}
	g.mu.Lock()
	reviewed := g.reviews > 0
	g.mu.Unlock()
	if reviewed {
		return false
	}
	paths, err := g.unreviewed(ctx)
	if err != nil {
		r.stopTracking(ctx, g.changes, err)
		return false
	}
	if len(paths) == 0 {
		return false
	}
	g.mu.Lock()
	nudge := !last && !g.nudged
	g.nudged = true
	g.mu.Unlock()
	if nudge {
		text := fmt.Sprintf(reviewNudge, len(paths), listPaths(paths), strings.Join(g.reviewers, reviewersSep))
		return r.Inbox.Push(InboxItem{Text: text, Source: InboxFromReviewGate})
	}
	r.emit(Event{Kind: EventWarning, Text: fmt.Sprintf(reviewWarning, len(paths), listPaths(paths), reviewNotRunReason)})
	return false
}

// unreviewed lists the files changed since the baseline, but only when the tree changed
// during this run.
func (g *reviewGate) unreviewed(ctx context.Context) ([]string, error) {
	store, root := g.changes.Store, g.changes.Root
	tree, err := store.Take(ctx, root)
	if err != nil || tree == g.start {
		return nil, err
	}
	base, ok, err := store.Baseline(ctx, root)
	if err != nil || !ok || base == tree {
		return nil, err
	}
	changes, err := store.Diff(ctx, root, base, tree)
	if err != nil {
		return nil, err
	}
	paths := make([]string, len(changes))
	for i, ch := range changes {
		paths[i] = ch.Path
	}
	return paths, nil
}

// MarkReviewed makes the project's current tree the review baseline: the user accepts
// every unreviewed change. It returns how many files that were.
func MarkReviewed(ctx context.Context, reg *tool.Registry) (int, error) {
	c := reviewTracker(reg)
	if c == nil {
		return 0, errNoTracking
	}
	if err := c.Store.Disabled(); err != nil {
		return 0, fmt.Errorf(trackingOffWarning, err)
	}
	tree, err := c.Store.Take(ctx, c.Root)
	if err != nil {
		return 0, err
	}
	base, ok, err := c.Store.Baseline(ctx, c.Root)
	if err != nil {
		return 0, err
	}
	n := 0
	if ok {
		changes, err := c.Store.Diff(ctx, c.Root, base, tree)
		if err != nil {
			return 0, err
		}
		if n = len(changes); n == 0 {
			return 0, nil
		}
	}
	return n, c.Store.SetBaseline(ctx, c.Root, tree)
}
