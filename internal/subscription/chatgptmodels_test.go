package subscription

import "testing"

func TestDecodeChatGPTModelsContextWindow(t *testing.T) {
	body := []byte(`{"models":[
		{"slug":"a","display_name":"A","visibility":"list","context_window":272000},
		{"slug":"b","display_name":"B","visibility":"list"},
		{"slug":"c","display_name":"C","visibility":"hide","context_window":1000}]}`)
	got, err := decodeChatGPTModels(body)
	if err != nil {
		t.Fatal(err)
	}
	want := []Model{{Slug: "a", DisplayName: "A", ContextWindow: 272000}, {Slug: "b", DisplayName: "B"}}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("got %v, want %v", got, want)
	}
}
