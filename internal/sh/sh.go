// Package sh splits shell command strings (as found in Dockerfile RUN
// instructions) into simple commands. It is not a full shell parser: it
// understands quoting, escapes, $(...) and backtick substitutions, and the
// control operators that separate commands, which is all the lint rules need.
package sh

import (
	"path"
	"strings"
)

// Segment is one simple command, e.g. `apt-get install -y curl`.
type Segment struct {
	// Words holds the command's words with quotes removed.
	Words []string
	// Sep is the control operator that follows this command:
	// "&&", "||", ";", "|", "&", "\n" or "" at the end of input.
	Sep string
}

// Name returns the command name, skipping leading variable assignments and
// wrappers such as sudo or env. Path prefixes are removed (/usr/bin/pip -> pip)
// except for relative executables like ./gradlew, which are returned as-is.
func (s Segment) Name() string {
	i := s.nameIndex()
	if i < 0 {
		return ""
	}
	w := s.Words[i]
	if strings.HasPrefix(w, "./") {
		return w
	}
	return path.Base(w)
}

// Args returns the words after the command name.
func (s Segment) Args() []string {
	i := s.nameIndex()
	if i < 0 {
		return nil
	}
	return s.Words[i+1:]
}

// HasArg reports whether any argument equals one of the given values.
func (s Segment) HasArg(vals ...string) bool {
	for _, a := range s.Args() {
		for _, v := range vals {
			if a == v {
				return true
			}
		}
	}
	return false
}

// Subcommand returns the first non-flag argument, e.g. "install" for
// `apt-get -y install curl`.
func (s Segment) Subcommand() string {
	for _, a := range s.Args() {
		if !strings.HasPrefix(a, "-") {
			return a
		}
	}
	return ""
}

var wrappers = map[string]bool{
	"sudo": true, "env": true, "time": true, "exec": true, "command": true,
	"nohup": true, "nice": true, "xargs": false,
}

func (s Segment) nameIndex() int {
	for i, w := range s.Words {
		if isAssignment(w) {
			continue
		}
		if wrappers[w] {
			continue
		}
		// flags directly after a wrapper (sudo -E, env -i)
		if i > 0 && strings.HasPrefix(w, "-") && wrappers[s.Words[i-1]] {
			continue
		}
		return i
	}
	return -1
}

func isAssignment(w string) bool {
	eq := strings.IndexByte(w, '=')
	if eq <= 0 {
		return false
	}
	for i, r := range w[:eq] {
		letter := r == '_' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z'
		digit := i > 0 && r >= '0' && r <= '9'
		if !letter && !digit {
			return false
		}
	}
	return true
}

// Split splits a shell command into simple commands. Leading "(" and "{"
// and trailing ")" and "}" grouping characters are stripped from words so
// that commands inside subshells are still recognised.
func Split(cmd string) []Segment {
	var (
		segs []Segment
		cur  Segment
		word strings.Builder
		in   bool // currently inside a word
	)
	flushWord := func() {
		if !in {
			return
		}
		w := word.String()
		word.Reset()
		in = false
		if len(cur.Words) == 0 {
			// grouping chars before a command: "(cd x", "{ make"
			w = strings.TrimLeft(w, "({")
			if w == "" {
				return
			}
		}
		if w == ")" || w == "}" {
			return
		}
		if !strings.ContainsAny(w, "({") {
			w = strings.TrimRight(w, ")}")
		}
		cur.Words = append(cur.Words, w)
	}
	flushSeg := func(sep string) {
		flushWord()
		if len(cur.Words) > 0 {
			cur.Sep = sep
			segs = append(segs, cur)
		} else if sep != "\n" && sep != "" && len(segs) > 0 && segs[len(segs)-1].Sep == "\n" {
			segs[len(segs)-1].Sep = sep
		}
		cur = Segment{}
	}

	rs := []rune(cmd)
	n := len(rs)
	for i := 0; i < n; i++ {
		c := rs[i]
		switch {
		case c == '\\' && i+1 < n:
			if rs[i+1] == '\n' { // line continuation
				i++
				continue
			}
			word.WriteRune(rs[i+1])
			in = true
			i++
		case c == '\'':
			in = true
			j := i + 1
			for j < n && rs[j] != '\'' {
				word.WriteRune(rs[j])
				j++
			}
			i = j
		case c == '"':
			in = true
			j := i + 1
			for j < n && rs[j] != '"' {
				if rs[j] == '\\' && j+1 < n && strings.ContainsRune("\"\\$`", rs[j+1]) {
					j++
				}
				word.WriteRune(rs[j])
				j++
			}
			i = j
		case c == '$' && i+1 < n && rs[i+1] == '(':
			in = true
			depth := 0
			j := i
			for ; j < n; j++ {
				word.WriteRune(rs[j])
				if rs[j] == '(' {
					depth++
				} else if rs[j] == ')' {
					depth--
					if depth == 0 {
						break
					}
				}
			}
			i = j
		case c == '`':
			in = true
			j := i + 1
			word.WriteRune(c)
			for j < n && rs[j] != '`' {
				word.WriteRune(rs[j])
				j++
			}
			if j < n {
				word.WriteRune('`')
			}
			i = j
		case c == '#' && !in:
			// comment until end of line
			for i < n && rs[i] != '\n' {
				i++
			}
			i--
		case c == '&' && i+1 < n && rs[i+1] == '&':
			flushSeg("&&")
			i++
		case c == '|' && i+1 < n && rs[i+1] == '|':
			flushSeg("||")
			i++
		case c == '&' && i+1 < n && rs[i+1] == '>':
			word.WriteRune(c)
			in = true
		case c == '&' && i > 0 && (rs[i-1] == '>' || rs[i-1] == '<'):
			word.WriteRune(c)
			in = true
		case c == ';' || c == '|' || c == '&' || c == '\n':
			flushSeg(string(c))
		case c == ' ' || c == '\t' || c == '\r':
			flushWord()
		default:
			word.WriteRune(c)
			in = true
		}
	}
	flushSeg("")
	return segs
}

// HasComment reports whether the command contains a shell comment ('#'
// starting a word outside quotes). Appending to such a command is unsafe
// because the appended text could end up inside the comment.
func HasComment(cmd string) bool {
	rs := []rune(cmd)
	inWord := false
	for i := 0; i < len(rs); i++ {
		c := rs[i]
		switch {
		case c == '\\':
			i++
			inWord = true
		case c == '\'' || c == '"':
			q := c
			i++
			for i < len(rs) && rs[i] != q {
				if q == '"' && rs[i] == '\\' {
					i++
				}
				i++
			}
			inWord = true
		case c == '#' && !inWord:
			return true
		case c == ' ' || c == '\t' || c == '\n' || c == ';' || c == '&' || c == '|' || c == '(':
			inWord = false
		default:
			inWord = true
		}
	}
	return false
}
