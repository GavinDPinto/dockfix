package cli

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/GavinDPinto/dockfix/internal/config"
	"github.com/GavinDPinto/dockfix/internal/dockerfile"
	"github.com/GavinDPinto/dockfix/internal/report"
	"github.com/GavinDPinto/dockfix/internal/rules"
)

type lintOptions struct {
	format  string
	output  string
	failOn  string
	context string
	explain bool
}

func (a *App) lintCmd() *cobra.Command {
	o := &lintOptions{}
	cmd := &cobra.Command{
		Use:   "lint [path...]",
		Short: "Report problems in Dockerfiles",
		Long: "Lint one or more Dockerfiles. A directory argument checks the Dockerfiles directly inside it\n" +
			"(Dockerfile, Containerfile, Dockerfile.*, *.Dockerfile). Use - to read from stdin.\n\n" +
			"Exit status: 0 when no finding reaches --fail-on, 1 when one does, 2 on errors.",
		Example: "  dockfix lint\n" +
			"  dockfix lint services/api/Dockerfile --explain\n" +
			"  dockfix lint --format sarif -o dockfix.sarif .",
		RunE: func(cmd *cobra.Command, args []string) error { return a.runLint(o, args) },
	}
	f := cmd.Flags()
	f.StringVarP(&o.format, "format", "f", "text", "output format: text, json or sarif")
	f.StringVarP(&o.output, "output", "o", "", "write the report to a file instead of stdout")
	f.StringVar(&o.failOn, "fail-on", "", "minimum severity that causes exit status 1: error, warning, info or none (default from config, else warning)")
	f.StringVar(&o.context, "context", "", "build context directory (default: the Dockerfile's directory)")
	f.BoolVar(&o.explain, "explain", false, "include each rule's explanation in text output")
	return cmd
}

func (a *App) runLint(o *lintOptions, args []string) error {
	switch o.format {
	case "text", "json", "sarif":
	default:
		return usageErr("--format must be text, json or sarif")
	}
	var flagFailOn *rules.Severity
	if o.failOn != "" {
		sev, err := config.ParseFailOn(o.failOn)
		if err != nil {
			return usageErr("%v", err)
		}
		flagFailOn = &sev
	}
	targets, err := resolveTargets(args)
	if err != nil {
		return err
	}

	var results []report.FileResult
	failed := false
	for _, p := range targets {
		cfg, err := a.configFor(p)
		if err != nil {
			return err
		}
		settings, _ := cfg.Settings()
		threshold, _ := cfg.FailOnSeverity()
		if flagFailOn != nil {
			threshold = *flagFailOn
		}
		content, err := a.readTarget(p)
		if err != nil {
			return &exitError{code: ExitError, err: err}
		}
		f, err := dockerfile.Parse(displayPath(p), content)
		if err != nil {
			return &exitError{code: ExitError, err: err}
		}
		findings := rules.Lint(&rules.Context{File: f, Dir: contextDir(p, o.context)}, settings)
		for _, fd := range findings {
			if fd.Severity >= threshold {
				failed = true
			}
		}
		results = append(results, report.FileResult{Path: displayPath(p), File: f, Findings: findings})
	}

	if _, err := a.useColor(a.Stdout); err != nil {
		return err // invalid --color value; checked before creating any file
	}
	w := a.Stdout
	var file *os.File
	if o.output != "" {
		file, err = os.Create(o.output)
		if err != nil {
			return &exitError{code: ExitError, err: err}
		}
		w = file
	}
	switch o.format {
	case "json":
		err = report.JSON(w, results, a.Version)
	case "sarif":
		err = report.SARIF(w, results, a.Version)
	default:
		color, _ := a.useColor(w)
		report.Text(w, results, report.TextOptions{Color: color, Explain: o.explain})
	}
	if file != nil {
		if cerr := file.Close(); err == nil {
			err = cerr
		}
	}
	if err != nil {
		return &exitError{code: ExitError, err: err}
	}
	if o.output != "" && o.format != "text" {
		s := report.Summarize(results)
		fmt.Fprintf(a.Stderr, "dockfix: wrote %s (%d problems in %d files)\n", o.output, s.Total(), s.Files)
	}
	if failed {
		return &exitError{code: ExitFindings}
	}
	return nil
}
