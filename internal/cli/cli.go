// Package cli implements the dockfix command line.
package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/GavinDPinto/dockfix/internal/config"
	"github.com/GavinDPinto/dockfix/internal/rules"
)

// Exit codes.
const (
	ExitOK       = 0
	ExitFindings = 1 // lint found problems at or above --fail-on; fix --check found fixes
	ExitError    = 2 // usage, I/O or parse errors
)

// App holds the I/O streams so the CLI can be driven from tests.
type App struct {
	Version string
	Stdin   io.Reader
	Stdout  io.Writer
	Stderr  io.Writer
	// Interactive overrides TTY detection for the fix confirmation prompt.
	Interactive *bool

	configPath string
	noConfig   bool
	colorMode  string
	configs    map[string]*config.Config
}

type exitError struct {
	code int
	err  error
}

func (e *exitError) Error() string {
	if e.err == nil {
		return ""
	}
	return e.err.Error()
}

// Execute runs dockfix with os streams and returns the exit code.
func Execute(version string) int {
	app := &App{Version: version, Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr}
	return app.Run(os.Args[1:])
}

// Run executes the CLI with args and returns the exit code.
func (a *App) Run(args []string) int {
	root := a.rootCmd()
	root.SetArgs(args)
	root.SetIn(a.Stdin)
	root.SetOut(a.Stdout)
	root.SetErr(a.Stderr)
	err := root.Execute()
	if err == nil {
		return ExitOK
	}
	var ee *exitError
	if errors.As(err, &ee) {
		if ee.err != nil {
			fmt.Fprintln(a.Stderr, "dockfix:", ee.err)
		}
		return ee.code
	}
	fmt.Fprintln(a.Stderr, "dockfix:", err)
	return ExitError
}

func (a *App) rootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:   "dockfix",
		Short: "Find and fix size, security and build-speed problems in Dockerfiles",
		Long: "dockfix analyzes Dockerfiles for image-size, security and build-cache problems and can\n" +
			"automatically fix many of them. It parses Dockerfiles with BuildKit's parser and never\n" +
			"needs a Docker daemon.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Version:       a.Version,
	}
	root.PersistentFlags().StringVarP(&a.configPath, "config", "c", "", "path to .dockfix.yaml (default: search from each Dockerfile's directory up to the repo root)")
	root.PersistentFlags().BoolVar(&a.noConfig, "no-config", false, "ignore .dockfix.yaml files")
	root.PersistentFlags().StringVar(&a.colorMode, "color", "auto", "colorize output: auto, always or never")
	root.AddCommand(a.lintCmd(), a.fixCmd(), a.rulesCmd(), a.explainCmd(), a.versionCmd())
	return root
}

func (a *App) versionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the dockfix version",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, _ []string) {
			fmt.Fprintln(a.Stdout, "dockfix", a.Version)
		},
	}
}

// useColor decides whether to emit ANSI colors on w.
func (a *App) useColor(w io.Writer) (bool, error) {
	switch a.colorMode {
	case "always":
		return true, nil
	case "never":
		return false, nil
	case "auto", "":
	default:
		return false, usageErr("--color must be auto, always or never")
	}
	if os.Getenv("NO_COLOR") != "" {
		return false, nil
	}
	if os.Getenv("FORCE_COLOR") != "" {
		return true, nil
	}
	return isTerminal(w) && os.Getenv("TERM") != "dumb", nil
}

func isTerminal(v any) bool {
	f, ok := v.(*os.File)
	if !ok {
		return false
	}
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

func usageErr(format string, args ...any) error {
	return &exitError{code: ExitError, err: fmt.Errorf(format, args...)}
}

// configFor returns the config that applies to a Dockerfile.
func (a *App) configFor(dockerfilePath string) (*config.Config, error) {
	if a.noConfig {
		return &config.Config{}, nil
	}
	p := a.configPath
	if p == "" {
		dir := "."
		if dockerfilePath != "-" {
			dir = filepath.Dir(dockerfilePath)
		}
		p = config.Discover(dir)
		if p == "" {
			return &config.Config{}, nil
		}
	}
	if a.configs == nil {
		a.configs = map[string]*config.Config{}
	}
	if c, ok := a.configs[p]; ok {
		return c, nil
	}
	c, err := config.Load(p)
	if err != nil {
		return nil, &exitError{code: ExitError, err: err}
	}
	a.configs[p] = c
	return c, nil
}

// dockerfileNames reports whether a file name looks like a Dockerfile.
func isDockerfileName(name string) bool {
	lower := strings.ToLower(name)
	if strings.HasSuffix(lower, ".dockerignore") {
		return false
	}
	return lower == "dockerfile" || lower == "containerfile" ||
		strings.HasPrefix(lower, "dockerfile.") || strings.HasPrefix(lower, "containerfile.") ||
		strings.HasSuffix(lower, ".dockerfile") || strings.HasSuffix(lower, ".containerfile")
}

// resolveTargets expands directory arguments into the Dockerfiles they
// contain (non-recursively). "-" means stdin.
func resolveTargets(args []string) ([]string, error) {
	if len(args) == 0 {
		args = []string{"."}
	}
	var out []string
	for _, arg := range args {
		if arg == "-" {
			out = append(out, arg)
			continue
		}
		st, err := os.Stat(arg)
		if err != nil {
			return nil, usageErr("%v", err)
		}
		if !st.IsDir() {
			out = append(out, arg)
			continue
		}
		entries, err := os.ReadDir(arg)
		if err != nil {
			return nil, usageErr("%v", err)
		}
		var found []string
		for _, e := range entries {
			if !e.IsDir() && isDockerfileName(e.Name()) {
				found = append(found, filepath.Join(arg, e.Name()))
			}
		}
		if len(found) == 0 {
			return nil, usageErr("no Dockerfile found in %s", arg)
		}
		sort.Strings(found)
		out = append(out, found...)
	}
	return out, nil
}

// readTarget reads a Dockerfile (or stdin for "-").
func (a *App) readTarget(p string) ([]byte, error) {
	if p == "-" {
		return io.ReadAll(a.Stdin)
	}
	return os.ReadFile(p)
}

// contextDir returns the build context for a Dockerfile.
func contextDir(p, override string) string {
	if override != "" {
		return override
	}
	if p == "-" {
		return ""
	}
	return filepath.Dir(p)
}

// displayPath is how a target is shown in reports: forward slashes on every
// OS, so output (and SARIF URIs) are the same everywhere.
func displayPath(p string) string {
	if p == "-" {
		return "<stdin>"
	}
	return filepath.ToSlash(p)
}

func (a *App) rulesCmd() *cobra.Command {
	var format string
	cmd := &cobra.Command{
		Use:   "rules",
		Short: "List all rules",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			switch format {
			case "text":
				a.printRulesTable()
			case "markdown", "md":
				fmt.Fprint(a.Stdout, RulesMarkdown())
			default:
				return usageErr("--format must be text or markdown")
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&format, "format", "f", "text", "output format: text or markdown")
	return cmd
}

func (a *App) printRulesTable() {
	fmt.Fprintf(a.Stdout, "%-6s  %-8s  %-13s  %-8s  %s\n", "ID", "SEVERITY", "CATEGORY", "AUTOFIX", "RULE")
	for _, r := range rules.All() {
		fmt.Fprintf(a.Stdout, "%-6s  %-8s  %-13s  %-8s  %s: %s\n", r.ID, r.Severity, r.Category, r.Autofix, r.Name, r.Title)
	}
}

func (a *App) explainCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "explain RULE",
		Short: "Explain a rule (by ID like DF020 or name like copy-before-deps)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			r := rules.Lookup(args[0])
			if r == nil {
				return usageErr("unknown rule %q (see `dockfix rules`)", args[0])
			}
			fmt.Fprintf(a.Stdout, "%s %s: %s\n\n", r.ID, r.Name, r.Title)
			fmt.Fprintf(a.Stdout, "Severity: %s   Category: %s   Autofix: %s\n\n", r.Severity, r.Category, r.Autofix)
			fmt.Fprintf(a.Stdout, "Why:\n  %s\n\nFix:\n  %s\n", r.Explanation, r.Fix)
			return nil
		},
	}
}

// RulesMarkdown renders docs/rules.md.
func RulesMarkdown() string {
	var b strings.Builder
	b.WriteString("# dockfix rules\n\n")
	b.WriteString("<!-- Generated by `dockfix rules --format markdown`; do not edit by hand. -->\n\n")
	b.WriteString("| ID | Name | Severity | Category | Autofix |\n|---|---|---|---|---|\n")
	for _, r := range rules.All() {
		fmt.Fprintf(&b, "| [%s](#%s-%s) | %s | %s | %s | %s |\n", r.ID, strings.ToLower(r.ID), r.Name, r.Name, r.Severity, r.Category, r.Autofix)
	}
	b.WriteString("\nAutofix `safe` fixes are applied by `dockfix fix --write`; `unsafe` fixes may change behaviour and need `--unsafe`.\n")
	for _, r := range rules.All() {
		fmt.Fprintf(&b, "\n## %s %s\n\n**%s**\n\n", r.ID, r.Name, r.Title)
		fmt.Fprintf(&b, "Severity: `%s` · Category: `%s` · Autofix: `%s`\n\n", r.Severity, r.Category, r.Autofix)
		fmt.Fprintf(&b, "%s\n\n**Fix:** %s\n", r.Explanation, r.Fix)
	}
	return b.String()
}
