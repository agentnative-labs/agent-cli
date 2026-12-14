package session

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

const createdID = "0a1b2c3d-4e5f-4a6b-8c7d-0123456789ab"

// dirNames lists the directory, so a leftover temporary file cannot hide behind a glob.
func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestCreateRefusesExistingID(t *testing.T) {
	r := recorder(t, "/p", t0)
	if err := r.Save(conversation(), nil, "fast", nil); err != nil {
		t.Fatal(err)
	}
	path := r.Store.path(r.Session.ID)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	other := New("/other", "agent", t0.Add(1))
	other.ID = r.Session.ID
	if err := r.Store.Create(other); !errors.Is(err, ErrExists) {
		t.Fatalf("error %v", err)
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
		t.Fatalf("existing file changed: %s", after)
	}
	if names := dirNames(t, r.Store.Dir); len(names) != 1 || names[0] != r.Session.ID+fileExt {
		t.Fatalf("directory holds %v", names)
	}
}

func TestCreateWritesEmptySession(t *testing.T) {
	s := recorder(t, "/p", t0).Store
	sess := New("/p", "default", t0)
	sess.ID = createdID
	if err := s.Create(sess); err != nil {
		t.Fatal(err)
	}
	got, err := s.Load(sess.ID)
	if err != nil || len(got.Messages) != 0 || got.Title != "" || !got.CallerID {
		t.Fatalf("loaded %+v: %v", got, err)
	}
	if fi, err := os.Stat(s.path(sess.ID)); err != nil || fi.Mode().Perm() != fileMode {
		t.Fatalf("mode: %v %v", fi, err)
	}
}

func TestCreateNormalisesAndValidatesID(t *testing.T) {
	s := recorder(t, "/p", t0).Store
	sess := New("/p", "default", t0)
	sess.ID = strings.ToUpper(createdID)
	if err := s.Create(sess); err != nil || sess.ID != createdID {
		t.Fatalf("id %q: %v", sess.ID, err)
	}
	if names := dirNames(t, s.Dir); len(names) != 1 || names[0] != createdID+fileExt {
		t.Fatalf("directory holds %v", names)
	}
	for _, bad := range []string{"", "../x", "not-a-uuid", createdID + "\n"} {
		sess := New("/p", "default", t0)
		sess.ID = bad
		if err := s.Create(sess); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if names := dirNames(t, s.Dir); len(names) != 1 {
		t.Fatalf("a malformed id left files: %v", names)
	}
}

func TestResetKeepsCallerChosenID(t *testing.T) {
	now := t0
	r := recorder(t, "/p", t0)
	r.Now = func() time.Time { return now }
	r.Session.ID = createdID
	if err := r.Store.Create(r.Session); err != nil {
		t.Fatal(err)
	}
	if err := r.Save(conversation(), &ClaudeCode{ID: "cc", Provider: "p", Seen: 2}, "fast", nil); err != nil {
		t.Fatal(err)
	}
	now = t0.Add(time.Hour)
	id, err := r.Reset()
	if err != nil || id != "" {
		t.Fatalf("reset: %q %v", id, err)
	}
	got, err := r.Store.Load(createdID)
	if err != nil || len(got.Messages) != 0 || got.Title != "" || got.Usage != nil || got.ClaudeCode != nil || !got.CallerID ||
		got.Cwd != "/p" || got.Agent != "default" || !got.Created.Equal(t0) || !got.Updated.Equal(now) {
		t.Fatalf("after reset %+v: %v", got, err)
	}
}

func TestResetGeneratedIDStartsNewSession(t *testing.T) {
	r := recorder(t, "/p", t0)
	old := r.Session.ID
	if err := r.Save(conversation(), nil, "fast", nil); err != nil {
		t.Fatal(err)
	}
	id, err := r.Reset()
	if err != nil || id == "" || id == old || r.Session.ID != id || r.Session.CallerID {
		t.Fatalf("reset: %q %v", id, err)
	}
	if got, err := r.Store.Load(old); err != nil || len(got.Messages) == 0 {
		t.Fatalf("old session %+v: %v", got, err)
	}
}

func TestLatestIgnoresEmptySessions(t *testing.T) {
	r := recorder(t, "/p", t0)
	first := r.Session
	if err := r.Save(conversation(), nil, "fast", nil); err != nil {
		t.Fatal(err)
	}
	empty := New("/p", "default", t0.Add(time.Hour))
	empty.ID = createdID
	if err := r.Store.Create(empty); err != nil {
		t.Fatal(err)
	}
	got, _, err := r.Store.Latest("/p")
	if err != nil || got.ID != first.ID {
		t.Fatalf("latest %+v: %v", got, err)
	}
	if list, _, err := r.Store.List("/p"); err != nil || len(list) != 2 {
		t.Fatalf("list %+v: %v", list, err)
	}
	only := Store{Dir: t.TempDir()}
	lone := New("/p", "default", t0)
	lone.ID = createdID
	if err := only.Create(lone); err != nil {
		t.Fatal(err)
	}
	if _, _, err := only.Latest("/p"); err == nil || !strings.Contains(err.Error(), "no session to continue") {
		t.Fatalf("only an empty session: %v", err)
	}
}

func TestParseID(t *testing.T) {
	const id = "0A1B2C3D-4e5f-1a6b-8c7d-0123456789AB"
	if got, err := ParseID(id); err != nil || got != "0a1b2c3d-4e5f-1a6b-8c7d-0123456789ab" {
		t.Fatalf("%q %v", got, err)
	}
	for _, bad := range []string{"", "x", id + "\n", id[:35], "0A1B2C3D4e5f1a6b8c7d0123456789AB"} {
		if _, err := ParseID(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
