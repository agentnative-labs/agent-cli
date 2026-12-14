// Package config loads the user's agent-cli configuration file.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.yaml.in/yaml/v4"
)

const (
	appDir   = "agent-cli"
	fileName = "config.yaml"
	// refSeparator splits a model reference into provider name and model id.
	refSeparator = "/"

	defaultGuardCommand      = "agent-guard"
	defaultGuardTimeout      = 10 * time.Second
	defaultMaxSteps          = 100
	defaultStreamIdleTimeout = 180 * time.Second
	defaultBashTimeout       = 120 * time.Second
	defaultBashMaxTimeout    = 30 * time.Minute
)

const exampleConfig = `default_model: sonnet
providers:
  openrouter:
    base_url: https://openrouter.ai/api/v1
    api_key_env: OPENROUTER_API_KEY
models:
  sonnet: openrouter/anthropic/claude-sonnet
`

type Config struct {
	DefaultModel string              `yaml:"default_model"`
	DefaultAgent string              `yaml:"default_agent"`
	Providers    map[string]Provider `yaml:"providers"`
	Models       map[string]string   `yaml:"models"`
	Guard        Guard               `yaml:"guard"`
	Limits       Limits              `yaml:"limits"`
	// Context maps an alias or a provider/model-id reference to a context window in tokens.
	Context map[string]int `yaml:"context"`
}

type Provider struct {
	BaseURL   string            `yaml:"base_url"`
	APIKeyEnv string            `yaml:"api_key_env"`
	Headers   map[string]string `yaml:"headers"`
}

type Guard struct {
	Command string        `yaml:"command"`
	Timeout time.Duration `yaml:"timeout"`
}

type Limits struct {
	MaxSteps          int           `yaml:"max_steps"`
	StreamIdleTimeout time.Duration `yaml:"stream_idle_timeout"`
	BashTimeout       time.Duration `yaml:"bash_timeout"`
	BashMaxTimeout    time.Duration `yaml:"bash_max_timeout"`
}

// Model is a resolved model reference.
type Model struct {
	ProviderName string
	Provider     Provider
	ID           string
}

// DefaultPath returns $XDG_CONFIG_HOME/agent-cli/config.yaml, falling back to ~/.config.
func DefaultPath() (string, error) {
	if dir := os.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(dir) {
		return filepath.Join(dir, appDir, fileName), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("locate config: %w", err)
	}
	return filepath.Join(home, ".config", appDir, fileName), nil
}

func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("config file not found at %s; create it with at least:\n\n%s", path, exampleConfig)
	}
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	cfg, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("config %s: %w", path, err)
	}
	return cfg, nil
}

func Parse(data []byte) (*Config, error) {
	var cfg Config
	if err := yaml.Load(data, &cfg, yaml.WithKnownFields()); err != nil {
		return nil, err
	}
	if cfg.DefaultModel == "" {
		return nil, errors.New("default_model is required")
	}
	for name, p := range cfg.Providers {
		if p.BaseURL == "" {
			return nil, fmt.Errorf("providers.%s.base_url is required", name)
		}
	}
	setDefault(&cfg.Guard.Command, defaultGuardCommand)
	setDefault(&cfg.Guard.Timeout, defaultGuardTimeout)
	setDefault(&cfg.Limits.MaxSteps, defaultMaxSteps)
	setDefault(&cfg.Limits.StreamIdleTimeout, defaultStreamIdleTimeout)
	setDefault(&cfg.Limits.BashTimeout, defaultBashTimeout)
	setDefault(&cfg.Limits.BashMaxTimeout, defaultBashMaxTimeout)
	return &cfg, nil
}

func setDefault[T comparable](v *T, def T) {
	var zero T
	if *v == zero {
		*v = def
	}
}

// ResolveModel looks ref up as an alias first, then splits it at the first slash
// into provider name and model id, since model ids themselves contain slashes.
func (c *Config) ResolveModel(ref string) (Model, error) {
	target := ref
	if alias, ok := c.Models[ref]; ok {
		target = alias
	}
	providerName, id, ok := strings.Cut(target, refSeparator)
	if !ok || providerName == "" || id == "" {
		return Model{}, fmt.Errorf("unknown model %q: not an alias and not in provider/model-id form", ref)
	}
	p, ok := c.Providers[providerName]
	if !ok {
		return Model{}, fmt.Errorf("model %q: unknown provider %q", ref, providerName)
	}
	return Model{ProviderName: providerName, Provider: p, ID: id}, nil
}

// ContextWindow looks ref up as written, then as its resolved provider/model-id;
// 0 means unknown.
func (c *Config) ContextWindow(ref string) int {
	if n, ok := c.Context[ref]; ok {
		return n
	}
	if m, err := c.ResolveModel(ref); err == nil {
		return c.Context[m.ProviderName+refSeparator+m.ID]
	}
	return 0
}

// APIKey reads the key from the environment at request time. Errors name the
// variable, never its value.
func (p Provider) APIKey() (string, error) {
	if p.APIKeyEnv == "" {
		return "", nil
	}
	key := os.Getenv(p.APIKeyEnv)
	if key == "" {
		return "", fmt.Errorf("environment variable %s (api_key_env) is not set", p.APIKeyEnv)
	}
	return key, nil
}

// SecretEnv names the variables holding provider credentials: api_key_env and those the headers reference.
func (c *Config) SecretEnv() []string {
	var names []string
	for _, p := range c.Providers {
		if p.APIKeyEnv != "" {
			names = append(names, p.APIKeyEnv)
		}
		for _, v := range p.Headers {
			os.Expand(v, func(name string) string {
				names = append(names, name)
				return ""
			})
		}
	}
	return names
}

// ExpandedHeaders returns the static headers with ${ENV_VAR} references expanded.
func (p Provider) ExpandedHeaders() map[string]string {
	out := make(map[string]string, len(p.Headers))
	for k, v := range p.Headers {
		out[k] = os.ExpandEnv(v)
	}
	return out
}
