package rules

import (
	"regexp"
	"strings"

	"github.com/GavinDPinto/dockfix/internal/dockerfile"
	"github.com/GavinDPinto/dockfix/internal/sh"
)

const maxInlineWidth = 100

func replaceEdit(ins *dockerfile.Instruction, lines []string) Edit {
	return Edit{Start: ins.StartLine, End: ins.EndLine, Lines: lines}
}

func insertEdit(before int, lines ...string) Edit {
	return Edit{Start: before, End: before - 1, Lines: lines}
}

func cloneLines(in []string) []string { return append([]string(nil), in...) }

// leadingAndStyle reports whether a multi-line RUN puts "&&" at the start
// of continuation lines rather than at the end.
func leadingAndStyle(raw []string) bool {
	for _, l := range raw[1:] {
		if strings.HasPrefix(strings.TrimSpace(l), "&&") {
			return true
		}
	}
	return false
}

func indentOf(s string) string {
	return s[:len(s)-len(strings.TrimLeft(s, " \t"))]
}

// continuationIndent picks the indentation for a new continuation line.
func continuationIndent(raw []string) string {
	if len(raw) > 1 {
		if ind := indentOf(raw[len(raw)-1]); ind != "" {
			return ind
		}
	}
	return "    "
}

// shellRunEditable reports whether a RUN can be rewritten textually: shell
// form, no heredoc, and no trailing shell comment that would swallow
// appended text.
func shellRunEditable(ctx *Context, ins *dockerfile.Instruction) bool {
	if !ctx.editable() || ins.Cmd != "run" || ins.JSON || ins.IsHeredoc() || len(ins.Args) != 1 {
		return false
	}
	cmd := strings.TrimSpace(ins.Args[0])
	// "a;" or "a &" followed by " && b" would be a syntax error.
	if cmd == "" || strings.HasSuffix(cmd, ";") || strings.HasSuffix(cmd, "&") || strings.HasSuffix(cmd, "|") {
		return false
	}
	return !sh.HasComment(cmd)
}

// appendToRun returns the RUN's source lines with "&& cmd" appended,
// matching the instruction's existing line-continuation style.
func appendToRun(raw []string, cmd string) []string {
	out := cloneLines(raw)
	last := strings.TrimRight(out[len(out)-1], " \t")
	if len(out) == 1 && len(last)+len(cmd)+4 <= maxInlineWidth {
		out[0] = last + " && " + cmd
		return out
	}
	ind := continuationIndent(raw)
	if len(raw) > 1 && leadingAndStyle(raw) {
		out[len(out)-1] = last + " \\"
		return append(out, ind+"&& "+cmd)
	}
	out[len(out)-1] = last + " && \\"
	return append(out, ind+cmd)
}

var keywordRe = regexp.MustCompile(`^\s*\S+\s*`)

// runBody returns the RUN's source lines with the leading keyword removed
// from the first line. Callers must ensure the RUN has no flags.
func runBody(raw []string) []string {
	out := cloneLines(raw)
	out[0] = keywordRe.ReplaceAllString(out[0], "")
	return out
}

// mergeRuns joins several RUN instructions into one. between holds the
// comment lines found between consecutive RUNs; they are kept as comment
// lines inside the continuation, which Dockerfile syntax allows.
func mergeRuns(raws [][]string, between [][]string) []string {
	out := cloneLines(raws[0])
	leading := len(raws[0]) > 1 && leadingAndStyle(raws[0])
	for k := 1; k < len(raws); k++ {
		ind := continuationIndent(out)
		if strings.HasPrefix(strings.TrimSpace(out[len(out)-1]), "&&") {
			ind = indentOf(out[len(out)-1])
		}
		last := strings.TrimRight(out[len(out)-1], " \t")
		if leading {
			out[len(out)-1] = last + " \\"
		} else {
			out[len(out)-1] = last + " && \\"
		}
		for _, c := range between[k-1] {
			out = append(out, ind+strings.TrimSpace(c))
		}
		body := runBody(raws[k])
		if leading {
			out = append(out, ind+"&& "+strings.TrimSpace(body[0]))
		} else {
			out = append(out, ind+strings.TrimSpace(body[0]))
		}
		out = append(out, body[1:]...)
	}
	return out
}
