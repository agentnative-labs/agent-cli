package tui

import (
	"image/color"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/agentnative-labs/agent-cli/internal/clipboard"
)

func TestPastedPathForms(t *testing.T) {
	dir := t.TempDir()
	plain, spaced := filepath.Join(dir, "plain.png"), filepath.Join(dir, "my shot (1).png")
	for _, p := range []string{plain, spaced} {
		if err := os.WriteFile(p, pngBytes(t, 3, 3, color.White), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	escaped := strings.NewReplacer(" ", `\ `, "(", `\(`, ")", `\)`).Replace(spaced)
	fileURL := (&url.URL{Scheme: fileURLScheme, Path: spaced}).String()
	cases := map[string]struct{ paste, want string }{
		"plain":            {plain, plain},
		"escaped":          {escaped, spaced},
		"single quoted":    {"'" + spaced + "'", spaced},
		"double quoted":    {`"` + spaced + `"`, spaced},
		"file url":         {fileURL, spaced},
		"localhost url":    {strings.Replace(fileURL, "file://", "file://localhost", 1), spaced},
		"surrounding ws":   {"  \t" + plain + " \n", plain},
		"escaped trailing": {escaped + "\n", spaced},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			clip := &fakeClipboard{}
			h := attachHarness(t, clip)
			h.send(tea.PasteMsg{Content: tc.paste})
			h.settled()
			if got := h.attachedPaths(); len(got) != 1 || got[0] != tc.want || h.m.input.Value() != "[Image #1]" || clip.count() != 0 {
				t.Fatalf("attachments %v, input %q, %d clipboard reads", got, h.m.input.Value(), clip.count())
			}
		})
	}
}

func TestPastedPathWorksWithoutClipboard(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.png")
	if err := os.WriteFile(path, pngBytes(t, 3, 3, color.White), 0o644); err != nil {
		t.Fatal(err)
	}
	h := attachHarness(t, nil)
	h.send(tea.PasteMsg{Content: path})
	h.settled()
	if h.m.input.Value() != "[Image #1]" {
		t.Fatalf("input %q", h.m.input.Value())
	}
}

func TestPastedNonImagesAreText(t *testing.T) {
	dir := t.TempDir()
	img := filepath.Join(dir, "a.png")
	text := filepath.Join(dir, "notes.png")
	if err := os.WriteFile(img, pngBytes(t, 3, 3, color.White), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(text, []byte("just text"), 0o644); err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		"text file": text,
		"missing":   filepath.Join(dir, "missing.png"),
		"directory": dir,
		"two lines": img + "\n" + img,
		"relative":  "a.png",
		"prose":     "look at " + img,
	}
	for name, paste := range cases {
		t.Run(name, func(t *testing.T) {
			clip := &fakeClipboard{imgs: []clipboard.Image{{Data: pngBytes(t, 2, 2, color.White)}}}
			h := attachHarness(t, clip)
			h.send(tea.PasteMsg{Content: paste})
			h.settled()
			if h.m.input.Value() != paste || len(h.m.attach.items) != 0 || clip.count() != 0 {
				t.Fatalf("input %q, %d attachments, %d reads", h.m.input.Value(), len(h.m.attach.items), clip.count())
			}
		})
	}
}
