package sh

import (
	"reflect"
	"testing"
)

func TestSplit(t *testing.T) {
	cases := []struct {
		in    string
		names []string
		seps  []string
	}{
		{"apt-get update && apt-get install -y curl", []string{"apt-get", "apt-get"}, []string{"&&", ""}},
		{"a; b || c | d & e", []string{"a", "b", "c", "d", "e"}, []string{";", "||", "|", "&", ""}},
		{`echo "a && b" 'c; d'`, []string{"echo"}, []string{""}},
		{"DEBIAN_FRONTEND=noninteractive sudo -E apt-get install x", []string{"apt-get"}, []string{""}},
		{"(cd /x && make) && /usr/bin/pip install y", []string{"cd", "make", "pip"}, []string{"&&", "&&", ""}},
		{"echo $(curl -s x | sh) && ls", []string{"echo", "ls"}, []string{"&&", ""}},
		{"cmd 2>&1 && next", []string{"cmd", "next"}, []string{"&&", ""}},
		{"a \\\n  && b", []string{"a", "b"}, []string{"&&", ""}},
		{"a # comment && b\nc", []string{"a", "c"}, []string{"\n", ""}},
		{"./gradlew build", []string{"./gradlew"}, []string{""}},
	}
	for _, c := range cases {
		segs := Split(c.in)
		var names, seps []string
		for _, s := range segs {
			names = append(names, s.Name())
			seps = append(seps, s.Sep)
		}
		if !reflect.DeepEqual(names, c.names) || !reflect.DeepEqual(seps, c.seps) {
			t.Errorf("Split(%q): names=%q seps=%q, want %q %q", c.in, names, seps, c.names, c.seps)
		}
	}
}

func TestSegmentHelpers(t *testing.T) {
	s := Split("apt-get -y install --no-install-recommends curl")[0]
	if s.Subcommand() != "install" {
		t.Errorf("Subcommand = %q", s.Subcommand())
	}
	if !s.HasArg("--no-install-recommends") || s.HasArg("--nope") {
		t.Error("HasArg")
	}
	q := Split(`echo "it's \"quoted\"" 'x y'`)[0]
	if want := []string{"echo", `it's "quoted"`, "x y"}; !reflect.DeepEqual(q.Words, want) {
		t.Errorf("Words = %q, want %q", q.Words, want)
	}
}

func TestHasComment(t *testing.T) {
	for in, want := range map[string]bool{
		"apt-get install x # tools": true,
		"echo '#notacomment'":       false,
		"echo a#b":                  false,
		"echo \"# no\" && ls":       false,
		"ls; # yes":                 true,
	} {
		if got := HasComment(in); got != want {
			t.Errorf("HasComment(%q) = %v", in, got)
		}
	}
}
