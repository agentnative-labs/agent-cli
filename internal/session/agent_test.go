package session

import "testing"

func TestSetAgentIsSavedAndSurvivesReset(t *testing.T) {
	r := recorder(t, "/p", t0)
	r.SetAgent("reviewer")
	if err := r.Save(conversation(), nil, "fast", nil); err != nil {
		t.Fatal(err)
	}
	got, err := r.Store.Load(r.Session.ID)
	if err != nil || got.Agent != "reviewer" {
		t.Fatalf("saved agent %+v: %v", got, err)
	}
	if _, err := r.Reset(); err != nil || r.Session.Agent != "reviewer" {
		t.Fatalf("agent after reset %q: %v", r.Session.Agent, err)
	}
}
