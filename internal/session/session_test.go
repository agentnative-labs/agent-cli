package session

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/llm"
)

var t0 = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func conversation() []llm.Message {
	return []llm.Message{
		{Role: llm.RoleSystem, Content: "system prompt"},
		{Role: llm.RoleUser, Content: "read   a.txt\nplease"},
		{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{{ID: "c1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "read", Arguments: `{"path":"a.txt"}`}}}},
		{Role: llm.RoleTool, ToolCallID: "c1", Content: "hi"},
		{Role: llm.RoleAssistant, Content: "it says hi"},
	}
}

func recorder(t *testing.T, cwd string, now time.Time) *Recorder {
	t.Helper()
	return &Recorder{Store: Store{Dir: filepath.Join(t.TempDir(), "sessions")}, Session: New(cwd, "default", now), Now: func() time.Time { return now }}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	r := recorder(t, "/p", t0)
	usage := &llm.Usage{PromptTokens: 10, CompletionTokens: 2, TotalTokens: 12}
	msgs := conversation()
	if err := r.Save(msgs, nil, "fast", usage); err != nil {
		t.Fatal(err)
	}
	got, err := r.Store.Load(r.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Messages, msgs[1:]) {
		t.Fatalf("messages %+v", got.Messages)
	}
	if got.Version != FormatVersion || got.Cwd != "/p" || got.Agent != "default" || got.Model != "fast" || *got.Usage != *usage ||
		got.Title != "read a.txt please" || !got.Created.Equal(t0) || !got.Updated.Equal(t0) {
		t.Fatalf("meta %+v", got.Meta)
	}
	data, err := os.ReadFile(r.Store.path(r.Session.ID))
	if err != nil || strings.Contains(string(data), "system prompt") {
		t.Fatalf("system prompt persisted or unreadable: %v", err)
	}
}

func TestSaveModesAndAtomicity(t *testing.T) {
	r := recorder(t, "/p", t0)
	if err := r.Save(conversation()[:1], nil, "", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(r.Store.Dir); !os.IsNotExist(err) {
		t.Fatalf("a conversation without messages was written: %v", err)
	}
	for range 2 {
		if err := r.Save(conversation(), nil, "", nil); err != nil {
			t.Fatal(err)
		}
	}
	dir, err := os.Stat(r.Store.Dir)
	if err != nil || dir.Mode().Perm() != dirMode {
		t.Fatalf("dir mode %v %v", dir.Mode(), err)
	}
	entries, err := os.ReadDir(r.Store.Dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != r.Session.ID+fileExt {
		t.Fatalf("entries %v %v; temporary files must not remain", entries, err)
	}
	if fi, err := entries[0].Info(); err != nil || fi.Mode().Perm() != fileMode {
		t.Fatalf("file mode %v %v", fi.Mode(), err)
	}
}

func TestTitleTruncated(t *testing.T) {
	long := strings.Repeat("é", titleMaxLen+5)
	if got := Title([]llm.Message{{Role: llm.RoleUser, Content: long}}); got != strings.Repeat("é", titleMaxLen) {
		t.Fatalf("title %q", got)
	}
}

func TestClaudeCodeField(t *testing.T) {
	r := recorder(t, "/p", t0)
	cc := &ClaudeCode{ID: NewID(), Provider: "claude", Seen: 4}
	if err := r.Save(conversation(), cc, "claude/haiku", nil); err != nil {
		t.Fatal(err)
	}
	if got, err := r.Store.Load(r.Session.ID); err != nil || got.ClaudeCode == nil || *got.ClaudeCode != *cc {
		t.Fatalf("round trip %+v %v", got, err)
	}
	old := `{"version":1,"id":"old","cwd":"/p","agent":"default","messages":[{"role":"user","content":"hi"}]}`
	if err := os.WriteFile(r.Store.path("old"), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := r.Store.Load("old"); err != nil || got.ClaudeCode != nil || len(got.Messages) != 1 {
		t.Fatalf("file without the field: %+v %v", got, err)
	}
}

func TestNewID(t *testing.T) {
	re := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	if a, b := NewID(), NewID(); !re.MatchString(a) || a == b {
		t.Fatalf("ids %s %s", a, b)
	}
}

// save stores a session with a fixed id, directory and update time.
func save(t *testing.T, store Store, id, cwd string, updated time.Time) {
	t.Helper()
	s := &Session{Meta: Meta{Version: FormatVersion, ID: id, Cwd: cwd, Agent: "default", Created: t0, Updated: updated}, Messages: conversation()[1:]}
	if err := store.Save(s); err != nil {
		t.Fatal(err)
	}
}

func TestLatestAndList(t *testing.T) {
	store := Store{Dir: t.TempDir()}
	if _, _, err := store.Latest("/p"); err == nil || !strings.Contains(err.Error(), "no session to continue in /p") {
		t.Fatalf("empty store: %v", err)
	}
	save(t, store, "old", "/p", t0)
	save(t, store, "new", "/p", t0.Add(time.Hour))
	save(t, store, "other", "/q", t0.Add(2*time.Hour))
	got, _, err := store.Latest("/p")
	if err != nil || got.ID != "new" {
		t.Fatalf("latest %v %v", got, err)
	}
	list, _, err := store.List("")
	if err != nil || len(list) != 3 || list[0].ID != "other" || list[2].ID != "old" || list[0].MessageCount != 4 {
		t.Fatalf("list %+v %v", list, err)
	}
}

func TestResolve(t *testing.T) {
	store := Store{Dir: t.TempDir()}
	save(t, store, "abc1", "/p", t0)
	save(t, store, "abc2", "/p", t0)
	save(t, store, "abc", "/p", t0)
	save(t, store, "xyz", "/p", t0)
	for prefix, want := range map[string]string{"abc": "abc", "abc1": "abc1", "x": "xyz"} {
		if s, err := store.Resolve(prefix); err != nil || s.ID != want {
			t.Errorf("%s: %v %v", prefix, s, err)
		}
	}
	if _, err := store.Resolve("ab"); err == nil || !strings.Contains(err.Error(), "ambiguous") || !strings.Contains(err.Error(), "abc1") || strings.Contains(err.Error(), "xyz") {
		t.Errorf("ambiguous: %v", err)
	}
	if _, err := store.Resolve("q"); err == nil || !strings.Contains(err.Error(), `no session matches "q"`) || !strings.Contains(err.Error(), "xyz") {
		t.Errorf("unknown: %v", err)
	}
}

func TestCorruptAndUnknownVersion(t *testing.T) {
	store := Store{Dir: t.TempDir()}
	save(t, store, "good", "/p", t0)
	bad := filepath.Join(store.Dir, "bad"+fileExt)
	for content, want := range map[string]string{"{not json": "invalid JSON", `{"version": 99}`: "unknown format version 99"} {
		if err := os.WriteFile(bad, []byte(content), fileMode); err != nil {
			t.Fatal(err)
		}
		got, warnings, err := store.Latest("/p")
		if err != nil || got.ID != "good" || len(warnings) != 1 || !strings.Contains(warnings[0], bad) || !strings.Contains(warnings[0], want) {
			t.Errorf("%s: %v %v %v", content, got, warnings, err)
		}
		if list, warnings, err := store.List(""); err != nil || len(list) != 1 || len(warnings) != 1 {
			t.Errorf("list: %v %v %v", list, warnings, err)
		}
		if _, err := store.Resolve("bad"); err == nil || !strings.Contains(err.Error(), bad) || !strings.Contains(err.Error(), want) {
			t.Errorf("resolve broken: %v", err)
		}
		if s, err := store.Resolve("go"); err != nil || s.ID != "good" {
			t.Errorf("resolve good beside a broken file: %v %v", s, err)
		}
	}
}

func TestCanonicalDir(t *testing.T) {
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if CanonicalDir(link) != CanonicalDir(real) {
		t.Fatalf("%s and %s differ", CanonicalDir(link), CanonicalDir(real))
	}
}

func TestDefaultDir(t *testing.T) {
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	if dir, err := DefaultDir(); err != nil || dir != filepath.Join(state, appDir, sessionsDir) {
		t.Fatalf("%s %v", dir, err)
	}
	home := t.TempDir()
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("HOME", home)
	if dir, err := DefaultDir(); err != nil || dir != filepath.Join(home, ".local", "state", appDir, sessionsDir) {
		t.Fatalf("%s %v", dir, err)
	}
}
