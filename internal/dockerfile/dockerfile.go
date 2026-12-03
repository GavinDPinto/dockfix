// Package dockerfile wraps the BuildKit Dockerfile parser and exposes a
// small model (instructions grouped into build stages) that the lint rules
// and autofixes work on.
package dockerfile

import (
	"bytes"
	"fmt"
	"os"
	"path"
	"regexp"
	"strings"

	"github.com/moby/buildkit/frontend/dockerfile/parser"

	"github.com/GavinDPinto/dockfix/internal/sh"
)

// File is a parsed Dockerfile.
type File struct {
	Path         string
	Lines        []string // source lines without line endings
	EOL          string   // "\n" or "\r\n"
	TrailingNL   bool
	Instructions []*Instruction
	Stages       []*Stage
	GlobalArgs   map[string]string // ARGs declared before the first FROM
	EscapeToken  rune
}

// Instruction is a single Dockerfile instruction.
type Instruction struct {
	Cmd       string // lower-case instruction name: "run", "copy", ...
	Args      []string
	Flags     []string // e.g. "--from=build"
	JSON      bool     // exec form, e.g. RUN ["echo", "hi"]
	Heredocs  []parser.Heredoc
	Original  string
	StartLine int // 1-based, inclusive
	EndLine   int // 1-based, inclusive
	Comments  []string
	Stage     *Stage // nil for instructions before the first FROM
	Index     int    // position in File.Instructions

	segs []sh.Segment
}

// Stage is a build stage, starting at a FROM instruction.
type Stage struct {
	Index        int
	Name         string // lower-cased "AS" name, may be empty
	From         *Instruction
	BaseRaw      string   // image as written, e.g. "${BASE}" or "node:20"
	Base         ImageRef // BaseRaw with global ARG defaults substituted
	Dynamic      bool     // BaseRaw references a variable that could not be resolved
	Parent       *Stage   // set when the base is an earlier stage
	Instructions []*Instruction
}

// ParseFile reads and parses the Dockerfile at path.
func ParseFile(p string) (*File, error) {
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	return Parse(p, b)
}

// Parse parses Dockerfile content. path is only used for reporting.
func Parse(p string, content []byte) (*File, error) {
	content = bytes.TrimPrefix(content, []byte("\xef\xbb\xbf"))
	f := &File{Path: p, EOL: "\n", GlobalArgs: map[string]string{}}
	text := string(content)
	if strings.Contains(text, "\r\n") {
		f.EOL = "\r\n"
		text = strings.ReplaceAll(text, "\r\n", "\n")
	}
	f.TrailingNL = strings.HasSuffix(text, "\n")
	text = strings.TrimSuffix(text, "\n")
	if text != "" {
		f.Lines = strings.Split(text, "\n")
	}

	res, err := parser.Parse(bytes.NewReader(content))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	f.EscapeToken = res.EscapeToken

	var cur *Stage
	for i, n := range res.AST.Children {
		ins := &Instruction{
			Cmd:       strings.ToLower(n.Value),
			Flags:     n.Flags,
			JSON:      n.Attributes["json"],
			Heredocs:  n.Heredocs,
			Original:  n.Original,
			StartLine: n.StartLine,
			EndLine:   n.EndLine,
			Comments:  n.PrevComment,
			Index:     i,
		}
		for x := n.Next; x != nil; x = x.Next {
			ins.Args = append(ins.Args, x.Value)
		}
		f.Instructions = append(f.Instructions, ins)

		if ins.Cmd == "from" {
			cur = f.newStage(ins)
			continue
		}
		ins.Stage = cur
		if cur == nil {
			if ins.Cmd == "arg" {
				for _, kv := range ins.ArgPairs() {
					f.GlobalArgs[kv.Key] = kv.Value
				}
			}
			continue
		}
		cur.Instructions = append(cur.Instructions, ins)
	}
	if len(f.Stages) == 0 {
		return nil, fmt.Errorf("%s: no FROM instruction found", p)
	}
	return f, nil
}

func (f *File) newStage(ins *Instruction) *Stage {
	s := &Stage{Index: len(f.Stages), From: ins}
	ins.Stage = s
	if len(ins.Args) > 0 {
		s.BaseRaw = ins.Args[0]
	}
	if len(ins.Args) >= 3 && strings.EqualFold(ins.Args[1], "as") {
		s.Name = strings.ToLower(ins.Args[2])
	}
	resolved, ok := f.expand(s.BaseRaw)
	s.Dynamic = !ok
	if ok {
		for _, prev := range f.Stages {
			if prev.Name != "" && strings.EqualFold(prev.Name, resolved) {
				s.Parent = prev
				break
			}
		}
		if s.Parent == nil {
			s.Base = ParseImageRef(resolved)
		}
	}
	f.Stages = append(f.Stages, s)
	return s
}

var varRe = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(?::?[-+][^}]*)?\}|\$([A-Za-z_][A-Za-z0-9_]*)`)

// expand substitutes global ARG defaults. ok is false when a referenced
// variable has no default value.
func (f *File) expand(s string) (string, bool) {
	ok := true
	out := varRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := varRe.FindStringSubmatch(m)
		name := sub[1]
		if name == "" {
			name = sub[2]
		}
		if v, found := f.GlobalArgs[name]; found && v != "" {
			return v
		}
		// ${VAR:-default}
		if i := strings.Index(m, ":-"); i > 0 {
			return strings.TrimSuffix(m[i+2:], "}")
		}
		ok = false
		return m
	})
	return out, ok
}

// FinalStage returns the last stage, which is what `docker build` produces
// by default.
func (f *File) FinalStage() *Stage {
	return f.Stages[len(f.Stages)-1]
}

// Render serialises Lines back to file content.
func (f *File) Render() []byte {
	return RenderLines(f.Lines, f.EOL, f.TrailingNL)
}

// RenderLines joins lines with eol, optionally adding a trailing newline.
func RenderLines(lines []string, eol string, trailingNL bool) []byte {
	s := strings.Join(lines, eol)
	if trailingNL && len(lines) > 0 {
		s += eol
	}
	return []byte(s)
}

// Raw returns the source lines of the instruction.
func (f *File) Raw(ins *Instruction) []string {
	if ins.StartLine < 1 || ins.EndLine > len(f.Lines) {
		return nil
	}
	return f.Lines[ins.StartLine-1 : ins.EndLine]
}

// Chain returns the stage followed by the stages it inherits from.
func (s *Stage) Chain() []*Stage {
	var out []*Stage
	for c := s; c != nil; c = c.Parent {
		out = append(out, c)
	}
	return out
}

// RootBase returns the external image the stage ultimately builds on.
func (s *Stage) RootBase() (ImageRef, bool) {
	c := s
	for c.Parent != nil {
		c = c.Parent
	}
	if c.Dynamic {
		return ImageRef{}, false
	}
	return c.Base, true
}

// Workdir returns the working directory in effect just before the
// instruction at position idx of the stage (len(Instructions) for the end
// of the stage), following inherited stages.
func (s *Stage) Workdir(idx int) string {
	wd := "/"
	if s.Parent != nil {
		wd = s.Parent.Workdir(len(s.Parent.Instructions))
	}
	for i, ins := range s.Instructions {
		if i >= idx {
			break
		}
		if ins.Cmd == "workdir" && len(ins.Args) > 0 {
			wd = ResolvePath(wd, ins.Args[0])
		}
	}
	return wd
}

// ResolvePath resolves p against dir, the way WORKDIR and COPY do.
func ResolvePath(dir, p string) string {
	if strings.HasPrefix(p, "/") {
		return path.Clean(p)
	}
	return path.Clean(path.Join(dir, p))
}

// Keyword returns the instruction keyword as written in the source
// (preserving case), e.g. "RUN" or "run".
func (i *Instruction) Keyword() string {
	fields := strings.Fields(i.Original)
	if len(fields) == 0 {
		return strings.ToUpper(i.Cmd)
	}
	return fields[0]
}

// Flag returns the value of a --name=value flag.
func (i *Instruction) Flag(name string) (string, bool) {
	for _, fl := range i.Flags {
		fl = strings.TrimPrefix(fl, "--")
		if fl == name {
			return "", true
		}
		if strings.HasPrefix(fl, name+"=") {
			return fl[len(name)+1:], true
		}
	}
	return "", false
}

// IsHeredoc reports whether the instruction uses heredoc syntax.
func (i *Instruction) IsHeredoc() bool { return len(i.Heredocs) > 0 }

// Command returns the shell command text of RUN/CMD/ENTRYPOINT, including
// heredoc bodies. Exec-form arguments are joined with spaces.
func (i *Instruction) Command() string {
	var b strings.Builder
	b.WriteString(strings.Join(i.Args, " "))
	for _, h := range i.Heredocs {
		b.WriteString("\n")
		b.WriteString(h.Content)
	}
	return b.String()
}

// Segments splits the instruction's command into simple shell commands.
func (i *Instruction) Segments() []sh.Segment {
	if i.segs == nil {
		if i.JSON {
			i.segs = []sh.Segment{{Words: append([]string(nil), i.Args...)}}
		} else {
			i.segs = sh.Split(i.Command())
		}
	}
	return i.segs
}

// KV is a key/value pair from ENV or ARG.
type KV struct {
	Key      string
	Value    string
	HasValue bool
}

// EnvPairs returns the variables set by an ENV instruction.
func (i *Instruction) EnvPairs() []KV {
	var out []KV
	// BuildKit encodes ENV as (key, value, separator) triplets.
	for j := 0; j+1 < len(i.Args); j += 3 {
		out = append(out, KV{Key: i.Args[j], Value: unquote(i.Args[j+1]), HasValue: true})
	}
	return out
}

// ArgPairs returns the build arguments declared by an ARG instruction.
func (i *Instruction) ArgPairs() []KV {
	var out []KV
	for _, a := range i.Args {
		k, v, ok := strings.Cut(a, "=")
		out = append(out, KV{Key: k, Value: unquote(v), HasValue: ok})
	}
	return out
}

func unquote(s string) string {
	if len(s) >= 2 && (s[0] == '"' && s[len(s)-1] == '"' || s[0] == '\'' && s[len(s)-1] == '\'') {
		return s[1 : len(s)-1]
	}
	return s
}

// Sources returns the source paths of COPY/ADD (all but the last argument).
func (i *Instruction) Sources() []string {
	if len(i.Args) < 2 {
		return nil
	}
	return i.Args[:len(i.Args)-1]
}

// Dest returns the destination of COPY/ADD.
func (i *Instruction) Dest() string {
	if len(i.Args) == 0 {
		return ""
	}
	return i.Args[len(i.Args)-1]
}

// CopiesFromContext reports whether a COPY/ADD reads from the build context
// (as opposed to another stage or image).
func (i *Instruction) CopiesFromContext() bool {
	if i.Cmd != "copy" && i.Cmd != "add" {
		return false
	}
	if _, ok := i.Flag("from"); ok {
		return false
	}
	for _, s := range i.Sources() {
		if !strings.HasPrefix(s, "<<") && !IsRemote(s) {
			return true
		}
	}
	return false
}

// CopiesWholeContext reports whether a COPY/ADD copies the entire build
// context (e.g. `COPY . .`).
func (i *Instruction) CopiesWholeContext() bool {
	if !i.CopiesFromContext() {
		return false
	}
	for _, s := range i.Sources() {
		switch strings.TrimRight(s, "/") {
		case ".", "", "./*", "*":
			return true
		}
	}
	return false
}

// IsRemote reports whether an ADD source is a URL or git reference.
func IsRemote(s string) bool {
	return strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") ||
		strings.HasPrefix(s, "git@") || strings.HasPrefix(s, "git://") ||
		strings.HasSuffix(s, ".git") && strings.Contains(s, "://")
}
