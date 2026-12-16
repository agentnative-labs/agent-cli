package tool

import (
	"context"
	"os/exec"
)

// program returns the ctags to run, or what is wrong with finding one. One search runs at a time
// and ends with the caller's context or ctagsDiscoveryTimeout. A finished search is kept, a
// failure included, so a missing program costs nothing per call; a search cut short by its
// caller is not kept, and the next call searches again.
func (t *Outline) program(ctx context.Context) (path, problem string, err error) {
	for {
		t.mu.Lock()
		if t.found {
			path, problem = t.ctags, t.problem
			t.mu.Unlock()
			return path, problem, nil
		}
		if wait := t.searching; wait != nil {
			t.mu.Unlock()
			select {
			case <-wait:
				continue
			case <-ctx.Done():
				return "", "", ctx.Err()
			}
		}
		done := make(chan struct{})
		t.searching = done
		t.mu.Unlock()

		path, problem = t.search(ctx)

		t.mu.Lock()
		t.searching = nil
		if ctx.Err() == nil {
			t.ctags, t.problem, t.found = path, problem, true
		}
		t.mu.Unlock()
		close(done)
		if err := ctx.Err(); err != nil {
			return "", "", err
		}
		return path, problem, nil
	}
}

func (t *Outline) search(ctx context.Context) (path, problem string) {
	look := t.lookPath
	if look == nil {
		look = exec.LookPath
	}
	ctx, cancel := context.WithTimeout(ctx, ctagsDiscoveryTimeout)
	defer cancel()
	path, _, problem = findCtags(ctx, look, t.HiddenEnv)
	return path, problem
}
