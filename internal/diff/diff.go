// Package diff produces unified diffs of small text files.
package diff

import (
	"fmt"
	"strings"
)

type opKind byte

const (
	opEqual  opKind = ' '
	opDelete opKind = '-'
	opInsert opKind = '+'
)

type op struct {
	kind opKind
	a, b int // line indexes in a and b (0-based)
}

// Lines splits text into lines, dropping a single trailing newline.
func Lines(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// Unified returns a unified diff of a and b with the given number of
// context lines, or "" when they are equal.
func Unified(aName, bName string, a, b []string, context int) string {
	ops := compute(a, b)
	changed := false
	for _, o := range ops {
		if o.kind != opEqual {
			changed = true
			break
		}
	}
	if !changed {
		return ""
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "--- %s\n+++ %s\n", aName, bName)

	// Group ops into hunks separated by more than 2*context equal lines.
	i := 0
	for i < len(ops) {
		for i < len(ops) && ops[i].kind == opEqual {
			i++
		}
		if i == len(ops) {
			break
		}
		start := i - context
		if start < 0 {
			start = 0
		}
		end := i
		for end < len(ops) {
			if ops[end].kind != opEqual {
				end++
				continue
			}
			run := end
			for run < len(ops) && ops[run].kind == opEqual {
				run++
			}
			if run == len(ops) || run-end > 2*context {
				end += min(context, run-end)
				break
			}
			end = run
		}
		writeHunk(&sb, a, b, ops[start:end])
		i = end
	}
	return sb.String()
}

func writeHunk(sb *strings.Builder, a, b []string, ops []op) {
	aStart, bStart, aLen, bLen := -1, -1, 0, 0
	for _, o := range ops {
		if o.kind != opInsert {
			if aStart < 0 {
				aStart = o.a
			}
			aLen++
		}
		if o.kind != opDelete {
			if bStart < 0 {
				bStart = o.b
			}
			bLen++
		}
	}
	// For empty ranges, unified diff uses the line before the hunk.
	if aStart < 0 {
		aStart = ops[0].a - 1
	}
	if bStart < 0 {
		bStart = ops[0].b - 1
	}
	fmt.Fprintf(sb, "@@ -%s +%s @@\n", rangeStr(aStart, aLen), rangeStr(bStart, bLen))
	for _, o := range ops {
		switch o.kind {
		case opEqual:
			sb.WriteString(" " + a[o.a] + "\n")
		case opDelete:
			sb.WriteString("-" + a[o.a] + "\n")
		case opInsert:
			sb.WriteString("+" + b[o.b] + "\n")
		}
	}
}

func rangeStr(start, n int) string {
	if n == 1 {
		return fmt.Sprintf("%d", start+1)
	}
	if n == 0 {
		return fmt.Sprintf("%d,0", start+1)
	}
	return fmt.Sprintf("%d,%d", start+1, n)
}

// compute returns an edit script from a to b using a longest common
// subsequence table. Dockerfiles are small, so O(n*m) is fine.
func compute(a, b []string) []op {
	n, m := len(a), len(b)
	lcs := make([][]int32, n+1)
	for i := range lcs {
		lcs[i] = make([]int32, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	var ops []op
	i, j := 0, 0
	for i < n || j < m {
		switch {
		case i < n && j < m && a[i] == b[j]:
			ops = append(ops, op{opEqual, i, j})
			i++
			j++
		case j < m && (i == n || lcs[i][j+1] >= lcs[i+1][j]):
			ops = append(ops, op{opInsert, i, j})
			j++
		default:
			ops = append(ops, op{opDelete, i, j})
			i++
		}
	}
	// Show deletions before insertions within a change block.
	for k := 0; k < len(ops); {
		if ops[k].kind == opEqual {
			k++
			continue
		}
		e := k
		for e < len(ops) && ops[e].kind != opEqual {
			e++
		}
		block := ops[k:e]
		var dels, ins []op
		for _, o := range block {
			if o.kind == opDelete {
				dels = append(dels, o)
			} else {
				ins = append(ins, o)
			}
		}
		copy(block, append(dels, ins...))
		k = e
	}
	return ops
}
