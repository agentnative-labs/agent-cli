package main

import (
	"fmt"

	"github.com/agentnative-labs/agent-cli/internal/config"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

const imageModelUnset = "image_model is not set in the config"

// imageTool builds the image tool from the profile-selected config. A bad image_model
// becomes the tool's Problem rather than a load error, so only image calls fail.
func imageTool(cwd string, cfg *config.Config) tool.Generate {
	t := tool.Generate{Cwd: cwd}
	if cfg.ImageModel == "" {
		t.Problem = imageModelUnset
		return t
	}
	m, err := cfg.ResolveModel(cfg.ImageModel)
	switch {
	case err != nil:
		t.Problem = fmt.Sprintf("image_model %q does not resolve: %v", cfg.ImageModel, err)
	case m.Provider.Type != config.ProviderOpenAI:
		t.Problem = fmt.Sprintf("image_model %q resolves to provider %s of type %s, which has no images endpoint; use an %s provider",
			cfg.ImageModel, m.ProviderName, m.Provider.Type, config.ProviderOpenAI)
	default:
		t.BaseURL, t.Model = m.Provider.BaseURL, m.ID
		t.Headers, t.APIKey = m.Provider.ExpandedHeaders, m.Provider.APIKey
	}
	return t
}
