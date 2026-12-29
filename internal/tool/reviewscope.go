package tool

import "sync"

// ReviewScope is what the reviewers of one top-level run diff against: the tree the run
// started from, moved on by each review. The run and all its subagents share one.
type ReviewScope struct {
	mu   sync.Mutex
	base string
}

func NewReviewScope(tree string) *ReviewScope {
	return &ReviewScope{base: tree}
}

func (s *ReviewScope) Base() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.base
}

// Advance replaces the base by the tree fn makes from it; an error keeps it. The lock is held
// across fn so that parallel reviewers of one run build on each other's result.
func (s *ReviewScope) Advance(fn func(base string) (string, error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tree, err := fn(s.base)
	if err != nil {
		return err
	}
	s.base = tree
	return nil
}
