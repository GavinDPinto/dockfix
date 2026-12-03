// Package config loads .dockfix.yaml.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"

	"github.com/GavinDPinto/dockfix/internal/rules"
)

// FileName is the config file dockfix looks for.
const FileName = ".dockfix.yaml"

// Config is the parsed contents of .dockfix.yaml.
//
//	# Rules to turn off entirely (IDs or names).
//	disable: [DF003, missing-healthcheck]
//	# Per-rule overrides.
//	rules:
//	  DF014: { severity: info }
//	  DF040: { enabled: false }
//	# Minimum severity that makes `dockfix lint` exit non-zero.
//	fail-on: warning
type Config struct {
	Disable []string              `yaml:"disable"`
	Rules   map[string]RuleConfig `yaml:"rules"`
	FailOn  string                `yaml:"fail-on"`

	// Path is where the config was loaded from ("" for defaults).
	Path string `yaml:"-"`
}

// RuleConfig overrides a single rule.
type RuleConfig struct {
	Enabled  *bool  `yaml:"enabled"`
	Severity string `yaml:"severity"`
}

// Load reads a config file.
func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c, err := Parse(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	c.Path = path
	return c, nil
}

// Parse parses config YAML, rejecting unknown keys and rules.
func Parse(b []byte) (*Config, error) {
	c := &Config{}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(c); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if _, err := c.Settings(); err != nil {
		return nil, err
	}
	if _, err := c.FailOnSeverity(); err != nil {
		return nil, err
	}
	return c, nil
}

// Discover looks for .dockfix.yaml in dir and its parents, stopping at the
// first directory that contains .git. It returns "" when none is found.
func Discover(dir string) string {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return ""
	}
	for {
		p := filepath.Join(dir, FileName)
		if _, err := os.Stat(p); err == nil {
			return p
		}
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return ""
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// Settings converts the config into rule settings.
func (c *Config) Settings() (rules.Settings, error) {
	s := rules.Settings{Disabled: map[string]bool{}, Severity: map[string]rules.Severity{}}
	if c == nil {
		return s, nil
	}
	for _, id := range c.Disable {
		r := rules.Lookup(id)
		if r == nil {
			return s, fmt.Errorf("disable: unknown rule %q", id)
		}
		s.Disabled[r.ID] = true
	}
	for id, rc := range c.Rules {
		r := rules.Lookup(id)
		if r == nil {
			return s, fmt.Errorf("rules: unknown rule %q", id)
		}
		if rc.Enabled != nil && !*rc.Enabled {
			s.Disabled[r.ID] = true
		}
		if rc.Enabled != nil && *rc.Enabled {
			delete(s.Disabled, r.ID)
		}
		if rc.Severity != "" {
			sev, err := rules.ParseSeverity(rc.Severity)
			if err != nil {
				return s, fmt.Errorf("rules.%s.severity: %w", id, err)
			}
			s.Severity[r.ID] = sev
		}
	}
	return s, nil
}

// FailOnSeverity returns the configured fail-on threshold (default
// warning). "none" returns None, so findings never fail the run.
func (c *Config) FailOnSeverity() (rules.Severity, error) {
	if c == nil || c.FailOn == "" {
		return rules.Warning, nil
	}
	return ParseFailOn(c.FailOn)
}

// None is a severity above every real one, used for --fail-on none.
const None rules.Severity = 100

// ParseFailOn parses a fail-on value: error, warning, info or none.
func ParseFailOn(s string) (rules.Severity, error) {
	if s == "none" || s == "never" {
		return None, nil
	}
	sev, err := rules.ParseSeverity(s)
	if err != nil {
		return 0, fmt.Errorf("fail-on: %w (or none)", err)
	}
	return sev, nil
}
