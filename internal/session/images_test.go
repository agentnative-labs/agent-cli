package session

import (
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/llm"
)

const imageMarker = "IMAGEBYTES"

// withImages is a conversation saved in the middle of a turn: a user message with an
// image and the loop's synthetic image message after the tool results.
func withImages() []llm.Message {
	img := []llm.Image{{MIME: "image/png", Data: []byte(imageMarker)}}
	msgs := conversation()
	msgs[1].Images = img
	return slices.Insert(msgs, 4, llm.Message{Role: llm.RoleUser, Images: img, Synthetic: true})
}

func TestSaveDropsImages(t *testing.T) {
	r := recorder(t, "/p", t0)
	if err := r.Save(withImages(), nil, "fast", nil); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(r.Store.path(r.Session.ID))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), imageMarker) || strings.Contains(string(data), "SU1BR0VCWVRFUw") {
		t.Fatalf("image bytes in the session file: %s", data)
	}
	got, err := r.Store.Load(r.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Messages, conversation()[1:]) || got.Title != "read a.txt please" {
		t.Fatalf("messages %+v title %q", got.Messages, got.Title)
	}
}

func TestTitleSkipsSyntheticMessage(t *testing.T) {
	msgs := []llm.Message{{Role: llm.RoleUser, Synthetic: true, Content: "Image from read a.png:"}, {Role: llm.RoleUser, Content: "real"}}
	if got := Title(msgs); got != "real" {
		t.Fatalf("title %q", got)
	}
}

// TestLoadFileWrittenBeforeImages reads a version 1 file as written before image support.
func TestLoadFileWrittenBeforeImages(t *testing.T) {
	store := Store{Dir: t.TempDir()}
	const id = "0f8fad5b-d9cb-469f-a165-70867728950e"
	file := `{"version":1,"id":"` + id + `","cwd":"/p","agent":"default","model":"fast","created":"2026-01-02T03:04:05Z","updated":"2026-01-02T03:04:05Z","title":"read a.txt please",` +
		`"messages":[{"role":"user","content":"read   a.txt\nplease"},{"role":"assistant","content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":"read","arguments":"{\"path\":\"a.txt\"}"}}]},` +
		`{"role":"tool","content":"hi","tool_call_id":"c1"},{"role":"assistant","content":"it says hi"}]}`
	if err := os.WriteFile(store.path(id), []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := store.Load(id)
	if err != nil || !reflect.DeepEqual(got.Messages, conversation()[1:]) {
		t.Fatalf("%v %+v", err, got)
	}
}
