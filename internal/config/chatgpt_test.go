package config

import (
	"strings"
	"testing"
)

func TestChatGPTProvider(t *testing.T) {
	cfg := parse(t, "default_model: plan/gpt-5\nproviders:\n  plan:\n    type: chatgpt\n")
	m, err := cfg.ResolveModel("plan/gpt-5")
	if err != nil || m.Provider.Type != ProviderChatGPT || m.ID != "gpt-5" {
		t.Fatalf("model %+v err %v", m, err)
	}
	for _, key := range []string{"base_url: https://x", "api_key_env: K", "headers: {A: b}", "command: c", "append_system_prompt: false"} {
		_, err := Parse([]byte("default_model: plan/m\nproviders:\n  plan:\n    type: chatgpt\n    " + key + "\n"))
		if err == nil || !strings.Contains(err.Error(), "are not allowed for type chatgpt") {
			t.Errorf("%s: err %v", key, err)
		}
	}
	_, err = Parse([]byte("default_model: p/m\nproviders:\n  p:\n    type: other\n"))
	if err == nil || !strings.Contains(err.Error(), "use openai, claude-code or chatgpt") {
		t.Fatalf("unknown type: %v", err)
	}
}
