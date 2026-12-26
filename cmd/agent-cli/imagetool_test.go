package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/config"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

const imageConfig = `default_model: openrouter/some/model
providers:
  openrouter:
    base_url: https://openrouter.example/api/v1
    api_key_env: AGENT_CLI_TEST_IMAGE_KEY
    headers:
      X-Title: images
  claude:
    type: claude-code
profiles:
  work:
    painter: openrouter/google/gemini-image
`

func imageToolFor(t *testing.T, imageModel, profile string) tool.Generate {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	src := imageConfig
	if imageModel != "" {
		src += "image_model: " + imageModel + "\n"
	}
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.SelectProfile(profile, t.TempDir(), ""); err != nil {
		t.Fatal(err)
	}
	return imageTool(t.TempDir(), cfg)
}

func TestImageToolProblems(t *testing.T) {
	t.Setenv(config.EnvProfile, "")
	for _, tc := range []struct{ name, ref, want string }{
		{"unset", "", imageModelUnset},
		{"unresolvable", "nowhere/model", `image_model "nowhere/model" does not resolve`},
		{"claude-code provider", "claude/sonnet", `image_model "claude/sonnet" resolves to provider claude of type claude-code`},
		{"profile alias without its profile", "painter", `image_model "painter" does not resolve`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := imageToolFor(t, tc.ref, "")
			if !strings.Contains(g.Problem, tc.want) || g.BaseURL != "" || g.APIKey != nil {
				t.Fatalf("tool = %+v, want problem containing %q", g, tc.want)
			}
		})
	}
}

func TestImageToolResolvesThroughProfile(t *testing.T) {
	t.Setenv(config.EnvProfile, "")
	t.Setenv("AGENT_CLI_TEST_IMAGE_KEY", "fake-key")
	g := imageToolFor(t, "painter", "work")
	if g.Problem != "" || g.BaseURL != "https://openrouter.example/api/v1" || g.Model != "google/gemini-image" {
		t.Fatalf("tool = %+v", g)
	}
	if key, err := g.APIKey(); err != nil || key != "fake-key" {
		t.Fatalf("key %q, %v", key, err)
	}
	if h := g.Headers(); h["X-Title"] != "images" {
		t.Fatalf("headers %v", h)
	}
}

func TestRegistryHasImageTool(t *testing.T) {
	cfg := &config.Config{}
	if _, ok := newRegistry(t.TempDir(), cfg, &tool.Changes{}).Get(tool.ImageName); !ok {
		t.Fatal("image tool not registered")
	}
}
