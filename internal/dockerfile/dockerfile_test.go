package dockerfile

import (
	"testing"
)

func TestParseStages(t *testing.T) {
	src := "# syntax=docker/dockerfile:1\nARG GO=1.22\nFROM --platform=$BUILDPLATFORM golang:${GO} AS Build\nWORKDIR /src\nWORKDIR app\nRUN go build\n\nFROM build AS test\nRUN go test\n\nFROM scratch\nCOPY --from=build /src/app/x /x\n"
	f, err := Parse("Dockerfile", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Stages) != 3 {
		t.Fatalf("got %d stages", len(f.Stages))
	}
	b := f.Stages[0]
	if b.Name != "build" || b.Base.Name != "golang" || b.Base.Tag != "1.22" || b.Dynamic {
		t.Errorf("stage 0 = %+v", b)
	}
	if fl, ok := b.From.Flag("platform"); !ok || fl != "$BUILDPLATFORM" {
		t.Errorf("platform flag = %q %v", fl, ok)
	}
	if f.Stages[1].Parent != b {
		t.Error("stage 1 should inherit from build")
	}
	if got := f.Stages[1].Workdir(0); got != "/src/app" {
		t.Errorf("inherited workdir = %q", got)
	}
	if !f.FinalStage().Base.IsScratch() {
		t.Error("final stage should be scratch")
	}
	if base, ok := f.Stages[1].RootBase(); !ok || base.Name != "golang" {
		t.Errorf("RootBase = %v %v", base, ok)
	}
	run := b.Instructions[2]
	if run.Cmd != "run" || run.StartLine != 6 || run.Keyword() != "RUN" {
		t.Errorf("run = %+v", run)
	}
}

func TestEnvArgCopy(t *testing.T) {
	f, err := Parse("Dockerfile", []byte("FROM a:1\nENV A=1 B=\"two words\"\nENV C legacy value\nARG X=1 Y\nCOPY --chown=1 a b /dst/\nCOPY . .\nADD https://x/y.tgz /\n"))
	if err != nil {
		t.Fatal(err)
	}
	ins := f.Stages[0].Instructions
	env := ins[0].EnvPairs()
	if len(env) != 2 || env[1].Key != "B" || env[1].Value != "two words" {
		t.Errorf("env = %+v", env)
	}
	if legacy := ins[1].EnvPairs(); len(legacy) != 1 || legacy[0].Value != "legacy value" {
		t.Errorf("legacy env = %+v", legacy)
	}
	args := ins[2].ArgPairs()
	if len(args) != 2 || !args[0].HasValue || args[1].HasValue {
		t.Errorf("args = %+v", args)
	}
	if src := ins[3].Sources(); len(src) != 2 || ins[3].Dest() != "/dst/" {
		t.Errorf("copy = %v -> %s", src, ins[3].Dest())
	}
	if ins[3].CopiesWholeContext() || !ins[4].CopiesWholeContext() || ins[5].CopiesFromContext() {
		t.Error("context detection")
	}
}

func TestImageRef(t *testing.T) {
	for in, want := range map[string]ImageRef{
		"node":                                {Name: "node"},
		"node:20-alpine":                      {Name: "node", Tag: "20-alpine"},
		"localhost:5000/team/app":             {Name: "localhost:5000/team/app"},
		"localhost:5000/team/app:1.2":         {Name: "localhost:5000/team/app", Tag: "1.2"},
		"ghcr.io/a/b:1@sha256:abc":            {Name: "ghcr.io/a/b", Tag: "1", Digest: "sha256:abc"},
		"gcr.io/distroless/static@sha256:abc": {Name: "gcr.io/distroless/static", Digest: "sha256:abc"},
	} {
		got := ParseImageRef(in)
		want.Raw = in
		if got != want {
			t.Errorf("ParseImageRef(%q) = %+v, want %+v", in, got, want)
		}
	}
	if r := ParseImageRef("docker.io/library/node:20"); r.Repo() != "node" {
		t.Errorf("Repo = %q", r.Repo())
	}
}

func TestRoundTrip(t *testing.T) {
	for _, src := range []string{
		"FROM a:1\r\nRUN x\r\n",
		"FROM a:1\nRUN x",
		"\xef\xbb\xbfFROM a:1\n",
	} {
		f, err := Parse("Dockerfile", []byte(src))
		if err != nil {
			t.Fatal(err)
		}
		want := src
		if want[0] == '\xef' {
			want = want[3:]
		}
		if got := string(f.Render()); got != want {
			t.Errorf("Render = %q, want %q", got, want)
		}
	}
}

func TestParseErrors(t *testing.T) {
	if _, err := Parse("Dockerfile", []byte("# only a comment\n")); err == nil {
		t.Error("expected error for Dockerfile without FROM")
	}
}
