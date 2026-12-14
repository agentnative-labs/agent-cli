package skill

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeSkill(t *testing.T, root, dir, content string) string {
	t.Helper()
	path := filepath.Join(root, dir, FileName)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDiscoverSkipsControlCharacterDirectory(t *testing.T) {
	root := t.TempDir()
	const dir = "bad\nIn x:"
	if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
		t.Skipf("filesystem refuses a control character in a directory name: %v", err)
	}
	writeSkill(t, root, dir, "---\nname: ok\ndescription: d\n---\nB")
	skills, warnings := Discover(Root{Dir: root, Source: "user"})
	if len(skills) != 0 || len(warnings) != 1 || !strings.Contains(warnings[0], "control character") {
		t.Fatalf("skills %+v warnings %q", skills, warnings)
	}
}

func TestDiscover(t *testing.T) {
	user, project := t.TempDir(), t.TempDir()
	userShared := writeSkill(t, user, "shared", "---\nname: shared\ndescription: user version\n---\nuser body\n")
	writeSkill(t, user, "hidden", "---\nname: hidden\ndescription: manual only\ndisable-model-invocation: true\n---\nh")
	writeSkill(t, project, "shared", "---\nname: shared\ndescription: project version\n---\nproject body")
	writeSkill(t, project, "renamed", "---\nname: other-name\ndescription: mismatched\n---\n")
	writeSkill(t, project, "nodesc", "---\nname: nodesc\n---\nbody")
	writeSkill(t, project, "colon", "---\nname: colon\ndescription: Use when: the user asks\n---\ncolon body")
	writeSkill(t, project, "nofront", "just text")
	if err := os.MkdirAll(filepath.Join(project, "empty-dir"), 0o755); err != nil {
		t.Fatal(err)
	}

	skills, warnings := Discover(Root{Dir: user, Source: "user"}, Root{Dir: project, Source: "project"}, Root{Dir: filepath.Join(project, "missing"), Source: "x"})
	got := map[string]Skill{}
	for _, s := range skills {
		got[s.Name] = s
	}
	if len(skills) != 4 {
		t.Fatalf("skills %+v", skills)
	}
	if s := got["shared"]; s.Source != "user" || s.Description != "user version" || s.Body != "user body" || s.Path != userShared {
		t.Fatalf("collision: %+v", s)
	}
	if !got["hidden"].Hidden || got["shared"].Hidden {
		t.Fatal("disable-model-invocation not honoured")
	}
	if s := got["colon"]; s.Description != "Use when: the user asks" || s.Body != "colon body" {
		t.Fatalf("fallback parse: %+v", s)
	}
	if _, ok := got["other-name"]; !ok {
		t.Fatal("mismatched name should still load")
	}
	if skills[0].Name != "colon" {
		t.Fatalf("not sorted: %s", skills[0].Name)
	}
	all := strings.Join(warnings, "\n")
	for _, want := range []string{"shared", "differs from its directory", "nodesc", "nofront"} {
		if !strings.Contains(all, want) {
			t.Errorf("warnings missing %q:\n%s", want, all)
		}
	}
	if len(warnings) != 4 {
		t.Fatalf("warnings %d:\n%s", len(warnings), all)
	}
}
