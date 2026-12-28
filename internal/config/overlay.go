package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"

	"go.yaml.in/yaml/v4"
)

// localFileName is the machine-local overlay, kept next to the main file and out of version control.
const localFileName = "config.local.yaml"

// overlay merges the local file next to path, when there is one, and returns the
// description of the source that whole-picture errors are reported against.
func (c *Config) overlay(path string) (string, error) {
	local := filepath.Join(filepath.Dir(path), localFileName)
	data, err := os.ReadFile(local)
	if errors.Is(err, fs.ErrNotExist) {
		return path, nil
	}
	if err != nil {
		return "", fmt.Errorf("read config %s: %w", local, err)
	}
	if !hasDocument(data) {
		return path, nil
	}
	over, err := decode(data)
	if err != nil {
		return "", fmt.Errorf("config %s: %w", local, err)
	}
	c.merge(over)
	c.LocalPath = local
	return path + " with " + local, nil
}

// hasDocument is false for a file with only whitespace or comments; a syntax error counts
// as a document so that decode reports it.
func hasDocument(data []byte) bool {
	l, err := yaml.NewLoader(bytes.NewReader(data))
	var v any
	return err != nil || !errors.Is(l.Load(&v), io.EOF)
}

// merge lays o over c: maps by key with o winning, a provider entry replaced whole,
// scalars and the guard, limits and tui fields wherever o sets them; a zero value counts as unset.
func (c *Config) merge(o *Config) {
	c.Providers = mergeMap(c.Providers, o.Providers)
	c.Models = mergeMap(c.Models, o.Models)
	c.Context = mergeMap(c.Context, o.Context)
	for name, aliases := range o.Profiles {
		if c.Profiles == nil {
			c.Profiles = map[string]map[string]string{}
		}
		c.Profiles[name] = mergeMap(c.Profiles[name], aliases)
	}
	override(&c.DefaultModel, o.DefaultModel)
	override(&c.DefaultAgent, o.DefaultAgent)
	override(&c.Profile, o.Profile)
	override(&c.ImageModel, o.ImageModel)
	// A pointer, so a local false counts as set.
	override(&c.TUI.Tables, o.TUI.Tables)
	override(&c.Guard.Command, o.Guard.Command)
	override(&c.Guard.Timeout, o.Guard.Timeout)
	override(&c.Limits.MaxSteps, o.Limits.MaxSteps)
	override(&c.Limits.MaxReviews, o.Limits.MaxReviews)
	override(&c.Limits.StreamIdleTimeout, o.Limits.StreamIdleTimeout)
	override(&c.Limits.BashTimeout, o.Limits.BashTimeout)
	override(&c.Limits.BashMaxTimeout, o.Limits.BashMaxTimeout)
}

func mergeMap[V any](dst, src map[string]V) map[string]V {
	if dst == nil && len(src) > 0 {
		dst = make(map[string]V, len(src))
	}
	maps.Copy(dst, src)
	return dst
}

func override[T comparable](v *T, set T) {
	var zero T
	if set != zero {
		*v = set
	}
}
