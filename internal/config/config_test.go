package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/GavinDPinto/dockfix/internal/rules"
)

func TestParse(t *testing.T) {
	c, err := Parse([]byte("disable: [DF003, missing-healthcheck]\nrules:\n  consecutive-run: { severity: info }\n  DF001: { enabled: false }\nfail-on: error\n"))
	if err != nil {
		t.Fatal(err)
	}
	s, _ := c.Settings()
	for _, id := range []string{"DF003", "DF040", "DF001"} {
		if !s.Disabled[id] {
			t.Errorf("%s should be disabled", id)
		}
	}
	if s.Severity["DF014"] != rules.Info {
		t.Error("DF014 severity override")
	}
	if sev, _ := c.FailOnSeverity(); sev != rules.Error {
		t.Errorf("fail-on = %v", sev)
	}
}

func TestParseErrors(t *testing.T) {
	for in, want := range map[string]string{
		"disable: [DF999]\n":                  "unknown rule",
		"rules:\n  nope: {severity: info}\n":  "unknown rule",
		"rules:\n  DF001: {severity: loud}\n": "unknown severity",
		"fail-on: sometimes\n":                "fail-on",
		"disabled: [DF001]\n":                 "field disabled not found",
	} {
		_, err := Parse([]byte(in))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Parse(%q) error = %v, want %q", in, err, want)
		}
	}
}

func TestEmptyAndDefaults(t *testing.T) {
	c, err := Parse(nil)
	if err != nil {
		t.Fatal(err)
	}
	if sev, _ := c.FailOnSeverity(); sev != rules.Warning {
		t.Error("default fail-on should be warning")
	}
	if sev, _ := ParseFailOn("none"); sev != None {
		t.Error("none")
	}
}

func TestDiscover(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "services", "api")
	for _, err := range []error{os.Mkdir(filepath.Join(root, ".git"), 0o755), os.MkdirAll(sub, 0o755)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	if p := Discover(sub); p != "" {
		t.Errorf("found unexpected config %s", p)
	}
	cfg := filepath.Join(root, FileName)
	if err := os.WriteFile(cfg, []byte("disable: [DF003]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if p := Discover(sub); p != cfg {
		t.Errorf("Discover = %q, want %q", p, cfg)
	}
	c, err := Load(cfg)
	if err != nil || c.Path != cfg {
		t.Errorf("Load: %v", err)
	}
}
