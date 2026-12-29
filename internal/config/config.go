// Package config loads the user's agent-cli configuration file.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v4"
)

const (
	appDir   = "agent-cli"
	fileName = "config.yaml"

	envXDGConfig = "XDG_CONFIG_HOME"
	envXDGState  = "XDG_STATE_HOME"

	// refSeparator splits a model reference into provider name and model id.
	refSeparator = "/"

	defaultGuardCommand      = "agent-guard"
	defaultGuardTimeout      = 10 * time.Second
	defaultMaxSteps          = 100
	defaultMaxReviews        = 3
	defaultStreamIdleTimeout = 180 * time.Second
	defaultBashTimeout       = 120 * time.Second
	defaultBashMaxTimeout    = 30 * time.Minute

	// ProviderOpenAI speaks the Chat Completions protocol; it is the default type.
	ProviderOpenAI = "openai"
	// ProviderClaudeCode runs each agent run through the installed Claude Code CLI.
	ProviderClaudeCode = "claude-code"
	// ProviderChatGPT uses a ChatGPT plan through `agent-cli login` instead of an API key.
	ProviderChatGPT = "chatgpt"

	defaultClaudeCommand = "claude"
)

const exampleConfig = `default_model: sonnet
providers:
  openrouter:
    base_url: https://openrouter.ai/api/v1
    api_key_env: OPENROUTER_API_KEY
models:
  sonnet: openrouter/anthropic/claude-sonnet-5.6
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
	// Profile names the default profile; Profiles maps a profile name to its aliases.
	Profile  string                       `yaml:"profile"`
	Profiles map[string]map[string]string `yaml:"profiles"`
	// ImageModel is the image tool's model reference. It is resolved where the tool is built,
	// with the profile selected, so a bad value disables only that tool.
	ImageModel string `yaml:"image_model"`
	TUI        TUI    `yaml:"tui"`

	// Active is the profile in effect (empty for none) and ActiveSource where it came from;
	// both are set by SelectProfile.
	Active       string `yaml:"-"`
	ActiveSource string `yaml:"-"`
	// LocalPath is the overlay file merged over the main file; empty when there was none.
	LocalPath string `yaml:"-"`
	// Warnings are problems that do not stop loading; each names its file.
	Warnings []string `yaml:"-"`
}

type Provider struct {
	Type      string            `yaml:"type"`
	BaseURL   string            `yaml:"base_url"`
	APIKeyEnv string            `yaml:"api_key_env"`
	Headers   map[string]string `yaml:"headers"`
	// Command and AppendSystemPrompt apply to claude-code providers only.
	Command            string `yaml:"command"`
	AppendSystemPrompt *bool  `yaml:"append_system_prompt"`
}

// AppendsSystemPrompt reports whether the agent prompt is appended to Claude Code's
// own system prompt rather than replacing it; unset means true.
func (p Provider) AppendsSystemPrompt() bool {
	return p.AppendSystemPrompt == nil || *p.AppendSystemPrompt
}

// TUI holds the chat's display settings.
type TUI struct {
	Tables *bool `yaml:"tables"`
}

// RendersTables reports whether the chat aligns markdown tables; unset means true.
func (c *Config) RendersTables() bool {
	return c.TUI.Tables == nil || *c.TUI.Tables
}

type Guard struct {
	Command string        `yaml:"command"`
	Timeout time.Duration `yaml:"timeout"`
}

type Limits struct {
	MaxSteps          int           `yaml:"max_steps"`
	MaxReviews        int           `yaml:"max_reviews"`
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

// Ref is the resolved provider/model-id reference.
func (m Model) Ref() string {
	return m.ProviderName + refSeparator + m.ID
}

// xdgDir returns the app directory under the absolute value of env, else under fallback in the home directory.
func xdgDir(env, fallback string) (string, error) {
	if dir := os.Getenv(env); filepath.IsAbs(dir) {
		return filepath.Join(dir, appDir), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("locate home directory for %s: %w", env, err)
	}
	return filepath.Join(home, fallback, appDir), nil
}

// DefaultPath returns $XDG_CONFIG_HOME/agent-cli/config.yaml, falling back to ~/.config.
func DefaultPath() (string, error) {
	dir, err := xdgDir(envXDGConfig, ".config")
	return filepath.Join(dir, fileName), err
}

func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("config file not found at %s; create it with at least:\n\n%s", path, exampleConfig)
	}
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	cfg, err := decode(data)
	if err != nil {
		return nil, fmt.Errorf("config %s: %w", path, err)
	}
	source, err := cfg.overlay(path)
	if err != nil {
		return nil, err
	}
	// Checks that need the whole picture run on the merged result.
	if err := cfg.finish(); err != nil {
		return nil, fmt.Errorf("config %s: %w", source, err)
	}
	for i, w := range cfg.Warnings {
		cfg.Warnings[i] = fmt.Sprintf("config %s: %s", source, w)
	}
	return cfg, nil
}

// decode reads one file strictly and checks what a single file can show: names and provider entries.
func decode(data []byte) (*Config, error) {
	var cfg Config
	if err := yaml.Load(data, &cfg, yaml.WithKnownFields()); err != nil {
		return nil, err
	}
	if err := cfg.checkNames(); err != nil {
		return nil, err
	}
	for name, p := range cfg.Providers {
		if err := p.check(); err != nil {
			return nil, fmt.Errorf("providers.%s.%w", name, err)
		}
		setDefault(&p.Type, ProviderOpenAI)
		if p.Type == ProviderClaudeCode {
			setDefault(&p.Command, defaultClaudeCommand)
		}
		cfg.Providers[name] = p
	}
	return &cfg, nil
}

// finish validates the complete configuration and fills in defaults.
func (c *Config) finish() error {
	if c.DefaultModel == "" {
		return errors.New("default_model is required")
	}
	if err := c.checkProfiles(); err != nil {
		return err
	}
	setDefault(&c.Guard.Command, defaultGuardCommand)
	setDefault(&c.Guard.Timeout, defaultGuardTimeout)
	setDefault(&c.Limits.MaxSteps, defaultMaxSteps)
	setDefault(&c.Limits.MaxReviews, defaultMaxReviews)
	setDefault(&c.Limits.StreamIdleTimeout, defaultStreamIdleTimeout)
	setDefault(&c.Limits.BashTimeout, defaultBashTimeout)
	setDefault(&c.Limits.BashMaxTimeout, defaultBashMaxTimeout)
	return nil
}

// check validates the keys allowed for the provider's type; errors start with the key name.
func (p Provider) check() error {
	switch p.Type {
	case "", ProviderOpenAI:
		if p.BaseURL == "" {
			return errors.New("base_url is required")
		}
		if p.Command != "" || p.AppendSystemPrompt != nil {
			return fmt.Errorf("command and append_system_prompt need type %s", ProviderClaudeCode)
		}
	case ProviderClaudeCode:
		if p.BaseURL != "" || p.APIKeyEnv != "" || len(p.Headers) > 0 {
			return fmt.Errorf("base_url, api_key_env and headers are not allowed for type %s", ProviderClaudeCode)
		}
	case ProviderChatGPT:
		if p.BaseURL != "" || p.APIKeyEnv != "" || len(p.Headers) > 0 || p.Command != "" || p.AppendSystemPrompt != nil {
			return fmt.Errorf("base_url, api_key_env, headers, command and append_system_prompt are not allowed for type %s", ProviderChatGPT)
		}
	default:
		return fmt.Errorf("type %q is unknown; use %s, %s or %s", p.Type, ProviderOpenAI, ProviderClaudeCode, ProviderChatGPT)
	}
	return nil
}

func setDefault[T comparable](v *T, def T) {
	var zero T
	if *v == zero {
		*v = def
	}
}

// ResolveModel looks ref up as an alias of the active profile, then of models, then
// splits it at the first slash into provider name and model id, since model ids
// themselves contain slashes.
func (c *Config) ResolveModel(ref string) (Model, error) {
	target := ref
	if alias, ok := c.Profiles[c.Active][ref]; ok {
		target = alias
	} else if alias, ok := c.Models[ref]; ok {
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

// ContextWindow looks ref up as written, then as its resolved provider/model-id, then
// as a models alias of that reference; 0 means unknown.
func (c *Config) ContextWindow(ref string) int {
	if n, ok := c.Context[ref]; ok {
		return n
	}
	m, err := c.ResolveModel(ref)
	if err != nil {
		return 0
	}
	full := m.Ref()
	if n, ok := c.Context[full]; ok {
		return n
	}
	// Sorted, so two aliases of one reference give the same window on every call.
	for _, alias := range slices.Sorted(maps.Keys(c.Models)) {
		if n, ok := c.Context[alias]; ok && c.Models[alias] == full {
			return n
		}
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
