// Package report renders lint findings as colored text, JSON or SARIF.
package report

import (
	"fmt"
	"io"
	"strings"

	"github.com/GavinDPinto/dockfix/internal/dockerfile"
	"github.com/GavinDPinto/dockfix/internal/rules"
)

// FileResult holds the findings for one Dockerfile.
type FileResult struct {
	Path     string
	File     *dockerfile.File
	Findings []rules.Finding
}

// Summary counts findings across files.
type Summary struct {
	Files    int `json:"files"`
	Errors   int `json:"errors"`
	Warnings int `json:"warnings"`
	Info     int `json:"info"`
	Fixable  int `json:"fixable"`
	// UnsafeFixable counts findings fixable only with --unsafe.
	UnsafeFixable int `json:"unsafeFixable"`
}

// Summarize counts findings by severity and fixability.
func Summarize(results []FileResult) Summary {
	s := Summary{Files: len(results)}
	for _, r := range results {
		for _, f := range r.Findings {
			switch f.Severity {
			case rules.Error:
				s.Errors++
			case rules.Warning:
				s.Warnings++
			default:
				s.Info++
			}
			switch f.Fixable() {
			case rules.SafeFix:
				s.Fixable++
			case rules.UnsafeFix:
				s.UnsafeFixable++
			}
		}
	}
	return s
}

// Total returns the number of findings.
func (s Summary) Total() int { return s.Errors + s.Warnings + s.Info }

// Palette applies ANSI colors when enabled.
type Palette struct{ Enabled bool }

func (p Palette) wrap(code, s string) string {
	if !p.Enabled || s == "" {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

func (p Palette) Bold(s string) string   { return p.wrap("1", s) }
func (p Palette) Dim(s string) string    { return p.wrap("2", s) }
func (p Palette) Red(s string) string    { return p.wrap("31", s) }
func (p Palette) Green(s string) string  { return p.wrap("32", s) }
func (p Palette) Yellow(s string) string { return p.wrap("33", s) }
func (p Palette) Blue(s string) string   { return p.wrap("34", s) }
func (p Palette) Cyan(s string) string   { return p.wrap("36", s) }

func (p Palette) severity(s rules.Severity) string {
	label := fmt.Sprintf("%-7s", s.String())
	switch s {
	case rules.Error:
		return p.wrap("1;31", label)
	case rules.Warning:
		return p.Yellow(label)
	default:
		return p.Blue(label)
	}
}

// TextOptions configure the text report.
type TextOptions struct {
	Color   bool
	Explain bool // include each rule's explanation
}

const indent = "        "

// Text writes a human-readable report.
func Text(w io.Writer, results []FileResult, opts TextOptions) {
	p := Palette{Enabled: opts.Color}
	for _, r := range results {
		if len(r.Findings) == 0 {
			continue
		}
		fmt.Fprintln(w, p.Bold(p.wrap("4", r.Path)))
		for _, f := range r.Findings {
			loc := "   -"
			if f.Line > 0 {
				loc = fmt.Sprintf("%4d", f.Line)
			}
			fix := ""
			switch f.Fixable() {
			case rules.SafeFix:
				fix = "  " + p.Green("[fixable]")
			case rules.UnsafeFix:
				fix = "  " + p.Dim("[fixable with --unsafe]")
			}
			fmt.Fprintf(w, "%s  %s  %s  %s%s\n", p.Dim(loc), p.severity(f.Severity), p.Bold(f.Rule.ID), f.Message, fix)
			if snip := snippet(r.File, f); snip != "" {
				fmt.Fprintf(w, "%s%s %s\n", indent, p.Dim("│"), p.Dim(snip))
			}
			if opts.Explain {
				for _, l := range wrap("why: "+f.Rule.Explanation, 92) {
					fmt.Fprintf(w, "%s%s\n", indent, p.Dim(l))
				}
			}
			for i, l := range wrap(f.FixText(), 92) {
				prefix := "  "
				if i == 0 {
					prefix = "↳ "
				}
				fmt.Fprintf(w, "%s%s%s\n", indent, p.Cyan(prefix), l)
			}
			if f.Suggestion != "" {
				fmt.Fprintf(w, "%s%s\n", indent, p.Bold("Suggested Dockerfile:"))
				for _, l := range strings.Split(strings.TrimRight(f.Suggestion, "\n"), "\n") {
					fmt.Fprintf(w, "%s%s %s\n", indent, p.Dim("┆"), l)
				}
			}
		}
		fmt.Fprintln(w)
	}
	writeSummary(w, Summarize(results), p)
}

func writeSummary(w io.Writer, s Summary, p Palette) {
	files := plural(s.Files, "file")
	if s.Total() == 0 {
		fmt.Fprintf(w, "%s No problems found (%s checked)\n", p.Green("✔"), files)
		return
	}
	mark := p.Yellow("✖")
	if s.Errors > 0 {
		mark = p.Red("✖")
	}
	fmt.Fprintf(w, "%s %s (%s, %s, %d info) in %s\n", mark, p.Bold(plural(s.Total(), "problem")),
		plural(s.Errors, "error"), plural(s.Warnings, "warning"), s.Info, files)
	switch {
	case s.Fixable > 0 && s.UnsafeFixable > 0:
		fmt.Fprintf(w, "  %d fixable with %s (%d more with --unsafe)\n", s.Fixable, p.Cyan("dockfix fix --write"), s.UnsafeFixable)
	case s.Fixable > 0:
		fmt.Fprintf(w, "  %d fixable with %s\n", s.Fixable, p.Cyan("dockfix fix --write"))
	case s.UnsafeFixable > 0:
		fmt.Fprintf(w, "  %d fixable with %s\n", s.UnsafeFixable, p.Cyan("dockfix fix --write --unsafe"))
	}
}

func plural(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, word)
	}
	return fmt.Sprintf("%d %ss", n, word)
}

func snippet(f *dockerfile.File, fd rules.Finding) string {
	if f == nil || fd.Line < 1 || fd.Line > len(f.Lines) {
		return ""
	}
	s := strings.TrimSpace(f.Lines[fd.Line-1])
	more := fd.EndLine > fd.Line
	const maxLen = 88
	if r := []rune(s); len(r) > maxLen {
		s = string(r[:maxLen])
		more = true
	}
	if more {
		s += " …"
	}
	return s
}

// wrap breaks text into lines of at most width runes at word boundaries.
// `code spans` are never split, so a line may exceed width to hold one.
func wrap(s string, width int) []string {
	var words []string
	for _, f := range strings.Fields(s) {
		n := len(words)
		if n > 0 && strings.Count(words[n-1], "`")%2 == 1 {
			words[n-1] += " " + f
			continue
		}
		words = append(words, f)
	}
	var lines []string
	var cur strings.Builder
	for _, word := range words {
		if cur.Len() > 0 && len([]rune(cur.String()))+1+len([]rune(word)) > width {
			lines = append(lines, cur.String())
			cur.Reset()
		}
		if cur.Len() > 0 {
			cur.WriteByte(' ')
		}
		cur.WriteString(word)
	}
	if cur.Len() > 0 {
		lines = append(lines, cur.String())
	}
	return lines
}
