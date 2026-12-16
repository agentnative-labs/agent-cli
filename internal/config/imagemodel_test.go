package config

import "testing"

func TestImageModelParsed(t *testing.T) {
	if cfg := parse(t, sample); cfg.ImageModel != "" {
		t.Fatalf("absent image_model = %q", cfg.ImageModel)
	}
	if cfg := parse(t, sample+"image_model: openrouter/google/gemini-image\n"); cfg.ImageModel != "openrouter/google/gemini-image" {
		t.Fatalf("image_model = %q", cfg.ImageModel)
	}
	// Resolved only where the tool is built, so a bad reference does not stop the config.
	if cfg := parse(t, sample+"image_model: nowhere/model\n"); cfg.ImageModel != "nowhere/model" {
		t.Fatalf("image_model = %q", cfg.ImageModel)
	}
}

func TestImageModelOverlay(t *testing.T) {
	cfg, err := Load(machine(t, shared+"image_model: public/shared-image\n", "image_model: llm-gateway/local-image\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ImageModel != "llm-gateway/local-image" {
		t.Fatalf("image_model = %q", cfg.ImageModel)
	}
	cfg, err = Load(machine(t, shared+"image_model: public/shared-image\n", local))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ImageModel != "public/shared-image" {
		t.Fatalf("image_model kept = %q", cfg.ImageModel)
	}
}
