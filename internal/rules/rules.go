// Package rules contains dockfix's lint checks and their autofixes.
package rules

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/GavinDPinto/dockfix/internal/dockerfile"
)

// Severity of a finding.
type Severity int

const (
	Info Severity = iota
	Warning
	Error
)

func (s Severity) String() string {
	switch s {
	case Error:
		return "error"
	case Warning:
		return "warning"
	default:
		return "info"
	}
}

// MarshalText implements encoding.TextMarshaler.
func (s Severity) MarshalText() ([]byte, error) { return []byte(s.String()), nil }

// UnmarshalText implements encoding.TextUnmarshaler.
func (s *Severity) UnmarshalText(b []byte) error {
	v, err := ParseSeverity(string(b))
	if err == nil {
		*s = v
	}
	return err
}

// ParseSeverity parses "error", "warning" or "info".
func ParseSeverity(s string) (Severity, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "error", "err":
		return Error, nil
	case "warning", "warn":
		return Warning, nil
	case "info", "note":
		return Info, nil
	}
	return Info, fmt.Errorf("unknown severity %q (want error, warning or info)", s)
}

// Category groups rules by what they protect.
type Category string

const (
	Security     Category = "security"
	Size         Category = "size"
	BuildSpeed   Category = "build-speed"
	BestPractice Category = "best-practice"
)

// FixSafety describes whether, and how safely, a finding can be autofixed.
type FixSafety int

const (
	NoFix FixSafety = iota
	// SafeFix is applied by `dockfix fix --write`.
	SafeFix
	// UnsafeFix can change behaviour and is only applied with --unsafe.
	UnsafeFix
)

func (f FixSafety) String() string {
	switch f {
	case SafeFix:
		return "safe"
	case UnsafeFix:
		return "unsafe"
	default:
		return "none"
	}
}

// MarshalText implements encoding.TextMarshaler.
func (f FixSafety) MarshalText() ([]byte, error) { return []byte(f.String()), nil }

// Rule is a single lint check.
type Rule struct {
	ID          string
	Name        string
	Category    Category
	Severity    Severity
	Title       string    // one-line summary
	Explanation string    // why it matters
	Fix         string    // how to fix it in general
	Autofix     FixSafety // best fix safety this rule can offer
	// FixOrder decides which fixes win when two touch the same lines in a
	// single pass; lower runs first. Losers are retried on the next pass.
	FixOrder int
	Check    func(*Context) []Finding
}

// Edit replaces source lines [Start, End] (1-based, inclusive) with Lines.
// An edit with End == Start-1 inserts Lines before line Start.
type Edit struct {
	Start int
	End   int
	Lines []string
}

// Finding is a problem reported by a rule.
type Finding struct {
	Rule       *Rule
	Severity   Severity
	Line       int // 0 for file-level findings
	EndLine    int
	Message    string
	Fix        string // specific fix advice; falls back to Rule.Fix
	Suggestion string // optional multi-line suggestion (e.g. a rewritten Dockerfile)
	Edits      []Edit
}

// Fixable returns how this specific finding can be fixed.
func (f Finding) Fixable() FixSafety {
	if len(f.Edits) == 0 {
		return NoFix
	}
	return f.Rule.Autofix
}

// FixText returns the specific fix advice, or the rule's general advice.
func (f Finding) FixText() string {
	if f.Fix != "" {
		return f.Fix
	}
	return f.Rule.Fix
}

// Context is what a rule inspects.
type Context struct {
	File *dockerfile.File
	// Dir is the build context directory. Empty means unknown, in which
	// case rules that need the filesystem are skipped.
	Dir string
}

func (c *Context) exists(rel string) bool {
	if c.Dir == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(c.Dir, filepath.FromSlash(rel)))
	return err == nil
}

func (c *Context) readFile(rel string) ([]byte, bool) {
	if c.Dir == "" {
		return nil, false
	}
	b, err := os.ReadFile(filepath.Join(c.Dir, filepath.FromSlash(rel)))
	return b, err == nil
}

// editable reports whether line-based autofixes can be produced. They
// assume the default backslash escape character.
func (c *Context) editable() bool { return c.File.EscapeToken == '\\' }

var registry = map[string]*Rule{}

func register(r *Rule) {
	if _, dup := registry[r.ID]; dup {
		panic("duplicate rule " + r.ID)
	}
	registry[r.ID] = r
}

// All returns every rule sorted by ID.
func All() []*Rule {
	out := make([]*Rule, 0, len(registry))
	for _, r := range registry {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Lookup finds a rule by ID (case-insensitive) or name.
func Lookup(idOrName string) *Rule {
	key := strings.TrimSpace(idOrName)
	if r, ok := registry[strings.ToUpper(key)]; ok {
		return r
	}
	for _, r := range registry {
		if strings.EqualFold(r.Name, key) {
			return r
		}
	}
	return nil
}

// Settings adjusts which rules run and at what severity.
type Settings struct {
	Disabled map[string]bool     // rule ID -> disabled
	Severity map[string]Severity // rule ID -> severity override
}

// Lint runs all enabled rules and returns findings sorted by line.
func Lint(ctx *Context, s Settings) []Finding {
	ignores := collectIgnores(ctx.File)
	var out []Finding
	for _, r := range All() {
		if s.Disabled[r.ID] || ignores.file[r.ID] || ignores.file["*"] {
			continue
		}
		for _, f := range r.Check(ctx) {
			f.Rule = r
			f.Severity = r.Severity
			if sev, ok := s.Severity[r.ID]; ok {
				f.Severity = sev
			}
			if f.EndLine < f.Line {
				f.EndLine = f.Line
			}
			if ignores.suppressed(r.ID, f.Line) {
				continue
			}
			out = append(out, f)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Line != out[j].Line {
			return out[i].Line < out[j].Line
		}
		return out[i].Rule.ID < out[j].Rule.ID
	})
	return out
}

// Inline suppression comments:
//
//	# dockfix-ignore DF001,DF003     (the next instruction)
//	# dockfix-ignore                 (all rules, next instruction)
//	# dockfix-ignore-file DF040      (whole file)
var ignoreRe = regexp.MustCompile(`(?i)^\s*#?\s*dockfix-ignore(-file)?\b[:=]?\s*(.*)$`)

type ignoreSet struct {
	file map[string]bool
	// lines maps an instruction's line range to the rules ignored there.
	lines []lineIgnore
}

type lineIgnore struct {
	start, end int
	ids        map[string]bool
}

func (s ignoreSet) suppressed(id string, line int) bool {
	for _, li := range s.lines {
		if line >= li.start && line <= li.end && (li.ids[id] || li.ids["*"]) {
			return true
		}
	}
	return false
}

func parseIgnoreIDs(s string) map[string]bool {
	ids := map[string]bool{}
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' }) {
		if f == "#" || strings.HasPrefix(f, "#") {
			break
		}
		if r := Lookup(f); r != nil {
			ids[r.ID] = true
		}
	}
	if len(ids) == 0 {
		ids["*"] = true
	}
	return ids
}

func collectIgnores(f *dockerfile.File) ignoreSet {
	set := ignoreSet{file: map[string]bool{}}
	for _, l := range f.Lines {
		t := strings.TrimSpace(l)
		if !strings.HasPrefix(t, "#") {
			continue
		}
		m := ignoreRe.FindStringSubmatch(t)
		if m != nil && m[1] != "" {
			for id := range parseIgnoreIDs(m[2]) {
				set.file[id] = true
			}
		}
	}
	for _, ins := range f.Instructions {
		// Only the comment block directly above the instruction counts.
		for ln := ins.StartLine - 1; ln >= 1; ln-- {
			t := strings.TrimSpace(f.Lines[ln-1])
			if !strings.HasPrefix(t, "#") {
				break
			}
			if m := ignoreRe.FindStringSubmatch(t); m != nil && m[1] == "" {
				set.lines = append(set.lines, lineIgnore{start: ins.StartLine, end: ins.EndLine, ids: parseIgnoreIDs(m[2])})
			}
		}
	}
	return set
}
