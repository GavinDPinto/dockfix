// Package fixer applies rule autofixes to a Dockerfile.
//
// Fixing runs in passes: lint, apply every non-overlapping fix, re-parse,
// repeat. Re-linting between passes lets fixes compose (merging RUNs first,
// then appending apt cleanup to the merged RUN) without each fix having to
// know about the others.
package fixer

import (
	"bytes"
	"fmt"
	"sort"

	"github.com/GavinDPinto/dockfix/internal/dockerfile"
	"github.com/GavinDPinto/dockfix/internal/rules"
)

const maxPasses = 10

// Options control which fixes are applied.
type Options struct {
	Unsafe     bool // also apply fixes that may change behaviour
	Settings   rules.Settings
	ContextDir string
}

// Applied records a fix that was applied.
type Applied struct {
	Rule    *rules.Rule
	Message string
}

// Result is the outcome of fixing one Dockerfile.
type Result struct {
	Path      string
	Original  []byte
	Fixed     []byte
	Applied   []Applied
	Remaining []rules.Finding // findings left after fixing
}

// Changed reports whether any fix modified the file.
func (r *Result) Changed() bool { return !bytes.Equal(r.Original, r.Fixed) }

// Fix applies all eligible autofixes to content.
func Fix(path string, content []byte, opts Options) (*Result, error) {
	res := &Result{Path: path, Original: content}
	cur := content
	for pass := 0; ; pass++ {
		f, err := dockerfile.Parse(path, cur)
		if err != nil {
			if pass == 0 {
				return nil, err
			}
			return nil, fmt.Errorf("internal error: autofix produced an invalid Dockerfile: %w", err)
		}
		findings := rules.Lint(&rules.Context{File: f, Dir: opts.ContextDir}, opts.Settings)
		res.Remaining = findings
		if pass == maxPasses {
			break
		}
		accepted := selectFixes(findings, opts.Unsafe)
		if len(accepted) == 0 {
			break
		}
		var edits []rules.Edit
		for _, fd := range accepted {
			edits = append(edits, fd.Edits...)
			res.Applied = append(res.Applied, Applied{Rule: fd.Rule, Message: fd.Message})
		}
		f.Lines = ApplyEdits(f.Lines, edits)
		cur = f.Render()
	}
	if len(res.Applied) == 0 {
		cur = content // keep the original bytes exactly (BOM, line endings)
	}
	res.Fixed = cur
	return res, nil
}

// selectFixes picks fixable findings in rule FixOrder, skipping any whose
// edits overlap an already selected fix. Skipped fixes are retried on the
// next pass against the updated file.
func selectFixes(findings []rules.Finding, unsafe bool) []rules.Finding {
	var cands []rules.Finding
	for _, fd := range findings {
		switch fd.Fixable() {
		case rules.SafeFix:
			cands = append(cands, fd)
		case rules.UnsafeFix:
			if unsafe {
				cands = append(cands, fd)
			}
		}
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].Rule.FixOrder != cands[j].Rule.FixOrder {
			return cands[i].Rule.FixOrder < cands[j].Rule.FixOrder
		}
		return cands[i].Line < cands[j].Line
	})
	var taken []rules.Edit
	var out []rules.Finding
	for _, fd := range cands {
		if overlapsAny(fd.Edits, taken) {
			continue
		}
		taken = append(taken, fd.Edits...)
		out = append(out, fd)
	}
	return out
}

func span(e rules.Edit) (int, int) {
	if e.End < e.Start {
		return e.Start, e.Start // insertion point
	}
	return e.Start, e.End
}

func overlapsAny(a, b []rules.Edit) bool {
	for _, x := range a {
		xs, xe := span(x)
		for _, y := range b {
			ys, ye := span(y)
			if xs <= ye && ys <= xe {
				return true
			}
		}
	}
	return false
}

// ApplyEdits applies non-overlapping edits to lines.
func ApplyEdits(lines []string, edits []rules.Edit) []string {
	sorted := append([]rules.Edit(nil), edits...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Start > sorted[j].Start })
	out := append([]string(nil), lines...)
	for _, e := range sorted {
		start := e.Start - 1
		end := e.End // exclusive index
		if e.End < e.Start {
			end = start
		}
		if start > len(out) {
			start = len(out)
		}
		if end > len(out) {
			end = len(out)
		}
		tail := append([]string(nil), out[end:]...)
		out = append(append(out[:start], e.Lines...), tail...)
	}
	return out
}
