package config

import (
	"os"
	"testing"
)

// TestMain keeps a developer's pinned profile out of every test.
func TestMain(m *testing.M) {
	_ = os.Unsetenv(EnvProfile)
	os.Exit(m.Run())
}

// Parse decodes and validates one file's content without any overlay.
func Parse(data []byte) (*Config, error) {
	cfg, err := decode(data)
	if err == nil {
		err = cfg.finish()
	}
	if err != nil {
		return nil, err
	}
	return cfg, nil
}
