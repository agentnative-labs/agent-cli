package session

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/llm"
)

func TestMessageTimeStoredInUTCToTheSecond(t *testing.T) {
	r := recorder(t, "/p", t0)
	at := time.Date(2026, 12, 27, 17, 3, 11, 987654321, time.FixedZone("", 3*60*60))
	msgs := []llm.Message{{Role: llm.RoleUser, Content: "timed", Time: at}, {Role: llm.RoleAssistant, Content: "untimed"}}
	if err := r.Save(msgs, nil, "m", nil); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(r.Store.path(r.Session.ID))
	if err != nil {
		t.Fatal(err)
	}
	if want := `"messages":[{"role":"user","content":"timed","time":"2026-12-27T14:03:11Z"},{"role":"assistant","content":"untimed"}]`; !strings.Contains(string(data), want) {
		t.Fatalf("file %s\nlacks %s", data, want)
	}
	got, err := r.Store.Load(r.Session.ID)
	if err != nil || !got.Messages[0].Time.Equal(at.Truncate(time.Second)) || !got.Messages[1].Time.IsZero() {
		t.Fatalf("loaded %+v %v", got, err)
	}
}

func TestFileWithoutTimesStaysWithoutTimes(t *testing.T) {
	store := Store{Dir: t.TempDir()}
	const messages = `"messages":[{"role":"user","content":"hi"},{"role":"assistant","content":"hello"}]`
	old := `{"version":1,"id":"old","cwd":"/p","agent":"default",` + messages + `}`
	if err := os.WriteFile(store.path("old"), []byte(old), fileMode); err != nil {
		t.Fatal(err)
	}
	s, err := store.Load("old")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save(s); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(store.path("old")); err != nil || !strings.Contains(string(data), messages) || !strings.Contains(string(data), `"version":1`) {
		t.Fatalf("saved back %s %v", data, err)
	}
}
