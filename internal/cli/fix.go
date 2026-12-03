package cli

import (
	"bufio"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/GavinDPinto/dockfix/internal/diff"
	"github.com/GavinDPinto/dockfix/internal/fixer"
	"github.com/GavinDPinto/dockfix/internal/report"
	"github.com/GavinDPinto/dockfix/internal/rules"
)

type fixOptions struct {
	write   bool
	unsafe  bool
	yes     bool
	check   bool
	context string
}

func (a *App) fixCmd() *cobra.Command {
	o := &fixOptions{}
	cmd := &cobra.Command{
		Use:   "fix [path...]",
		Short: "Show (and with --write, apply) automatic fixes",
		Long: "Compute automatic fixes and print them as a unified diff. With --write the changes are\n" +
			"written back to the Dockerfile after the diff is shown (asking for confirmation when run\n" +
			"interactively, unless --yes).\n\n" +
			"Safe fixes: merge consecutive RUNs, add apt/apk/yum cache cleanup, copy dependency\n" +
			"manifests before the full source for layer caching, replace ADD with COPY, add a non-root USER.\n" +
			"--unsafe also adds --no-install-recommends and rewrites single-stage compiled builds\n" +
			"as multi-stage builds; review those changes carefully.\n\n" +
			"With - as the path, the Dockerfile is read from stdin and the fixed file is written to stdout.",
		Example: "  dockfix fix                 # preview fixes for ./Dockerfile\n" +
			"  dockfix fix --write         # apply them\n" +
			"  dockfix fix --check .       # exit 1 if fixes are available (CI)\n" +
			"  dockfix fix - < Dockerfile > Dockerfile.fixed",
		RunE: func(cmd *cobra.Command, args []string) error { return a.runFix(o, args) },
	}
	f := cmd.Flags()
	f.BoolVarP(&o.write, "write", "w", false, "write fixes back to the files")
	f.BoolVar(&o.unsafe, "unsafe", false, "also apply fixes that can change behaviour")
	f.BoolVarP(&o.yes, "yes", "y", false, "do not ask for confirmation before writing")
	f.BoolVar(&o.check, "check", false, "exit with status 1 if any fixes are available (no files are written)")
	f.StringVar(&o.context, "context", "", "build context directory (default: the Dockerfile's directory)")
	return cmd
}

func (a *App) interactive() bool {
	if a.Interactive != nil {
		return *a.Interactive
	}
	return isTerminal(a.Stdin) && isTerminal(a.Stdout)
}

func (a *App) runFix(o *fixOptions, args []string) error {
	if o.check && o.write {
		return usageErr("--check and --write cannot be used together")
	}
	targets, err := resolveTargets(args)
	if err != nil {
		return err
	}
	color, err := a.useColor(a.Stdout)
	if err != nil {
		return err
	}
	p := report.Palette{Enabled: color}

	anyChanges := false
	for _, path := range targets {
		cfg, err := a.configFor(path)
		if err != nil {
			return err
		}
		settings, _ := cfg.Settings()
		content, err := a.readTarget(path)
		if err != nil {
			return &exitError{code: ExitError, err: err}
		}
		res, err := fixer.Fix(displayPath(path), content, fixer.Options{
			Unsafe: o.unsafe, Settings: settings, ContextDir: contextDir(path, o.context),
		})
		if err != nil {
			return &exitError{code: ExitError, err: err}
		}

		if path == "-" {
			// Filter mode: fixed Dockerfile on stdout, summary on stderr.
			if _, err := a.Stdout.Write(res.Fixed); err != nil {
				return err
			}
			a.printApplied(a.Stderr, report.Palette{}, res)
			anyChanges = anyChanges || res.Changed()
			continue
		}

		if !res.Changed() {
			fmt.Fprintf(a.Stdout, "%s %s: nothing to fix automatically\n", p.Green("✔"), displayPath(path))
			a.printRemaining(p, res)
			continue
		}
		anyChanges = true
		a.printDiff(p, displayPath(path), res)
		a.printApplied(a.Stdout, p, res)

		if !o.write {
			a.printRemaining(p, res)
			continue
		}
		if !o.yes && a.interactive() {
			ok, err := a.confirm(fmt.Sprintf("Apply these changes to %s? [y/N] ", displayPath(path)))
			if err != nil {
				return &exitError{code: ExitError, err: err}
			}
			if !ok {
				fmt.Fprintf(a.Stdout, "Skipped %s\n\n", displayPath(path))
				continue
			}
		}
		if err := writeFilePreservingMode(path, res.Fixed); err != nil {
			return &exitError{code: ExitError, err: err}
		}
		fmt.Fprintf(a.Stdout, "%s wrote %s\n", p.Green("✔"), displayPath(path))
		a.printRemaining(p, res)
	}
	if !o.write && anyChanges && !o.check && targets[0] != "-" {
		fmt.Fprintf(a.Stdout, "Run %s to apply these changes.\n", p.Cyan("dockfix fix --write"))
	}
	if o.check && anyChanges {
		return &exitError{code: ExitFindings}
	}
	return nil
}

func (a *App) printDiff(p report.Palette, path string, res *fixer.Result) {
	d := diff.Unified("a/"+path, "b/"+path, diff.Lines(string(res.Original)), diff.Lines(string(res.Fixed)), 3)
	for _, line := range strings.SplitAfter(d, "\n") {
		if line == "" {
			continue
		}
		text := strings.TrimSuffix(line, "\n")
		switch {
		case strings.HasPrefix(text, "+++"), strings.HasPrefix(text, "---"):
			text = p.Bold(text)
		case strings.HasPrefix(text, "@@"):
			text = p.Cyan(text)
		case strings.HasPrefix(text, "+"):
			text = p.Green(text)
		case strings.HasPrefix(text, "-"):
			text = p.Red(text)
		}
		fmt.Fprintln(a.Stdout, text)
	}
}

func (a *App) printApplied(w interface{ Write([]byte) (int, error) }, p report.Palette, res *fixer.Result) {
	if len(res.Applied) == 0 {
		return
	}
	counts := map[string]int{}
	byID := map[string]*rules.Rule{}
	for _, ap := range res.Applied {
		counts[ap.Rule.ID]++
		byID[ap.Rule.ID] = ap.Rule
	}
	ids := make([]string, 0, len(counts))
	for id := range counts {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	fmt.Fprintf(w, "\n%s\n", p.Bold(fmt.Sprintf("%s:", plural(len(res.Applied), "fix", "fixes"))))
	for _, id := range ids {
		n := ""
		if counts[id] > 1 {
			n = fmt.Sprintf(" (x%d)", counts[id])
		}
		fmt.Fprintf(w, "  %s %s%s\n", p.Bold(id), byID[id].Name, n)
	}
	fmt.Fprintln(w)
}

func (a *App) printRemaining(p report.Palette, res *fixer.Result) {
	n := len(res.Remaining)
	if n == 0 {
		return
	}
	ids := map[string]bool{}
	var list []string
	for _, f := range res.Remaining {
		if !ids[f.Rule.ID] {
			ids[f.Rule.ID] = true
			list = append(list, f.Rule.ID)
		}
	}
	fmt.Fprintf(a.Stdout, "%s %s need manual attention (%s); run %s for details\n\n",
		p.Yellow("!"), plural(n, "problem", "problems"), strings.Join(list, ", "), p.Cyan("dockfix lint"))
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

func (a *App) confirm(prompt string) (bool, error) {
	fmt.Fprint(a.Stdout, prompt)
	line, err := bufio.NewReader(a.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return false, nil
	}
	answer := strings.ToLower(strings.TrimSpace(line))
	return answer == "y" || answer == "yes", nil
}

func writeFilePreservingMode(path string, data []byte) error {
	mode := os.FileMode(0o644)
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
	}
	return os.WriteFile(path, data, mode)
}
