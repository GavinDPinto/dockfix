package rules

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/GavinDPinto/dockfix/internal/dockerfile"
)

func lintSrc(t *testing.T, src string, dir string) []Finding {
	t.Helper()
	f, err := dockerfile.Parse("Dockerfile", []byte(src))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return Lint(&Context{File: f, Dir: dir}, Settings{})
}

func byRule(fs []Finding, id string) []Finding {
	var out []Finding
	for _, f := range fs {
		if f.Rule.ID == id {
			out = append(out, f)
		}
	}
	return out
}

// applyOne applies the edits of the first finding for rule id.
func applyOne(t *testing.T, src, id string, dir string) string {
	t.Helper()
	fs := byRule(lintSrc(t, src, dir), id)
	if len(fs) == 0 {
		t.Fatalf("expected a %s finding", id)
	}
	if len(fs[0].Edits) == 0 {
		t.Fatalf("%s finding has no autofix", id)
	}
	f, _ := dockerfile.Parse("Dockerfile", []byte(src))
	lines := append([]string(nil), f.Lines...)
	// apply in reverse order so line numbers stay valid
	edits := fs[0].Edits
	for i := len(edits) - 1; i >= 0; i-- {
		e := edits[i]
		end := e.End
		if end < e.Start {
			end = e.Start - 1
		}
		tail := append([]string(nil), lines[end:]...)
		lines = append(append(lines[:e.Start-1], e.Lines...), tail...)
	}
	out := strings.Join(lines, "\n") + "\n"
	if _, err := dockerfile.Parse("fixed", []byte(out)); err != nil {
		t.Fatalf("fixed output does not parse: %v\n%s", err, out)
	}
	return out
}

type ruleCase struct {
	name string
	src  string
	want int // number of findings for the rule
}

func runCases(t *testing.T, id string, cases []ruleCase) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := byRule(lintSrc(t, c.src, ""), id)
			if len(got) != c.want {
				var msgs []string
				for _, f := range got {
					msgs = append(msgs, f.Message)
				}
				t.Fatalf("%s: got %d findings, want %d: %q", id, len(got), c.want, msgs)
			}
		})
	}
}

func TestRegistry(t *testing.T) {
	seen := map[string]bool{}
	for _, r := range All() {
		if r.Title == "" || r.Explanation == "" || r.Fix == "" || r.Check == nil {
			t.Errorf("%s is missing documentation or a check", r.ID)
		}
		if seen[r.Name] {
			t.Errorf("duplicate rule name %s", r.Name)
		}
		seen[r.Name] = true
		if Lookup(r.Name) != r || Lookup(strings.ToLower(r.ID)) != r {
			t.Errorf("Lookup failed for %s", r.ID)
		}
	}
	if Lookup("nope") != nil {
		t.Error("Lookup of unknown rule should be nil")
	}
}

func TestRootUser(t *testing.T) {
	runCases(t, "DF001", []ruleCase{
		{"no user", "FROM debian:12\nCMD [\"x\"]\n", 1},
		{"non-root user", "FROM debian:12\nUSER app\n", 0},
		{"explicit root", "FROM debian:12\nUSER app\nUSER root\n", 1},
		{"numeric root", "FROM debian:12\nUSER 0:0\n", 1},
		{"user only in builder", "FROM golang:1.22 AS b\nUSER app\nFROM debian:12\n", 1},
		{"inherited from stage", "FROM debian:12 AS base\nUSER app\nFROM base\nCMD x\n", 0},
		{"distroless nonroot", "FROM gcr.io/distroless/static:nonroot\n", 0},
		{"postgres drops privileges", "FROM postgres:16\n", 0},
	})

	cases := map[string]string{
		"FROM node:20\nCOPY . .\nCMD [\"node\", \"x\"]\n":      "COPY . .\nUSER node\nCMD",
		"FROM alpine:3.20\nRUN echo hi\nCMD [\"x\"]\n":         "RUN addgroup -S app && adduser -S -G app app\nUSER app\nCMD",
		"FROM python:3.12\nRUN echo hi\nEXPOSE 80\nCMD x\n":    "RUN groupadd --system app && useradd --system --gid app --create-home app\nUSER app\nEXPOSE",
		"FROM scratch\nCOPY app /app\nENTRYPOINT [\"/app\"]\n": "COPY app /app\nUSER 65532:65532\nENTRYPOINT",
		"FROM debian:12\n": "FROM debian:12\nRUN groupadd",
	}
	for src, want := range cases {
		if got := applyOne(t, src, "DF001", ""); !strings.Contains(got, want) {
			t.Errorf("fix for %q:\n%s\nwant to contain %q", src, got, want)
		}
	}

	// nginx needs root by default: report, but do not autofix.
	fs := byRule(lintSrc(t, "FROM nginx:1.27\n", ""), "DF001")
	if len(fs) != 1 || len(fs[0].Edits) != 0 || !strings.Contains(fs[0].Fix, "nginx-unprivileged") {
		t.Errorf("nginx: unexpected finding %+v", fs)
	}
}

func TestUnpinnedAndDigest(t *testing.T) {
	runCases(t, "DF002", []ruleCase{
		{"no tag", "FROM ubuntu\n", 1},
		{"latest", "FROM ubuntu:latest\n", 1},
		{"pinned", "FROM ubuntu:24.04\n", 0},
		{"digest only", "FROM ubuntu@sha256:abc\n", 0},
		{"registry port", "FROM localhost:5000/app\n", 1},
		{"scratch", "FROM scratch\n", 0},
		{"stage reference", "FROM ubuntu:24.04 AS base\nFROM base\n", 0},
		{"arg default", "ARG BASE=node:20\nFROM ${BASE}\n", 0},
		{"arg latest", "ARG BASE=node\nFROM $BASE\n", 1},
		{"unresolvable arg", "ARG BASE\nFROM ${BASE}\n", 0},
	})
	runCases(t, "DF003", []ruleCase{
		{"tag only", "FROM ubuntu:24.04\n", 1},
		{"digest", "FROM ubuntu:24.04@sha256:abc\n", 0},
		{"two stages", "FROM a:1 AS x\nFROM b:2\n", 2},
	})
}

func TestAptCleanup(t *testing.T) {
	runCases(t, "DF010", []ruleCase{
		{"missing", "FROM debian:12\nRUN apt-get update && apt-get install -y curl\n", 1},
		{"cleaned", "FROM debian:12\nRUN apt-get update && apt-get install -y curl && rm -rf /var/lib/apt/lists/*\n", 0},
		{"cache mount", "FROM debian:12\nRUN --mount=type=cache,target=/var/lib/apt apt-get update && apt-get install -y curl\n", 0},
		{"sudo apt", "FROM debian:12\nRUN sudo apt install -y curl\n", 1},
		{"unrelated", "FROM debian:12\nRUN echo apt-get install\n", 0},
	})
	got := applyOne(t, "FROM debian:12\nRUN apt-get update && apt-get install -y curl\n", "DF010", "")
	want := "RUN apt-get update && apt-get install -y curl && rm -rf /var/lib/apt/lists/*\n"
	if !strings.HasSuffix(got, want) {
		t.Errorf("got:\n%s", got)
	}
	// multi-line, leading && style
	src := "FROM debian:12\nRUN apt-get update \\\n    && apt-get install -y curl\n"
	got = applyOne(t, src, "DF010", "")
	want = "RUN apt-get update \\\n    && apt-get install -y curl \\\n    && rm -rf /var/lib/apt/lists/*\n"
	if !strings.HasSuffix(got, want) {
		t.Errorf("leading style:\n%s", got)
	}
	// trailing comment: no autofix (appended text would be commented out)
	fs := byRule(lintSrc(t, "FROM debian:12\nRUN apt-get install -y curl # tools\n", ""), "DF010")
	if len(fs) != 1 || len(fs[0].Edits) != 0 {
		t.Errorf("expected finding without edits, got %+v", fs)
	}
}

func TestAptRecommends(t *testing.T) {
	runCases(t, "DF011", []ruleCase{
		{"missing", "FROM debian:12\nRUN apt-get install -y curl\n", 1},
		{"present", "FROM debian:12\nRUN apt-get install -y --no-install-recommends curl\n", 0},
		{"apt option", "FROM debian:12\nRUN apt-get -o APT::Install-Recommends=false install -y curl\n", 0},
	})
	got := applyOne(t, "FROM debian:12\nRUN apt-get -y install curl && apt-get install --no-install-recommends -y git\n", "DF011", "")
	if !strings.Contains(got, "apt-get -y install --no-install-recommends curl && apt-get install --no-install-recommends -y git") {
		t.Errorf("got:\n%s", got)
	}
	if byRule(lintSrc(t, "FROM debian:12\nRUN apt-get install -y curl\n", ""), "DF011")[0].Fixable() != UnsafeFix {
		t.Error("DF011 should be an unsafe fix")
	}
}

func TestApk(t *testing.T) {
	runCases(t, "DF012", []ruleCase{
		{"missing", "FROM alpine:3.20\nRUN apk add curl\n", 1},
		{"no-cache", "FROM alpine:3.20\nRUN apk add --no-cache curl\n", 0},
		{"rm cache", "FROM alpine:3.20\nRUN apk add curl && rm -rf /var/cache/apk/*\n", 0},
	})
	for src, want := range map[string]string{
		"FROM alpine:3.20\nRUN apk add curl\n":                           "RUN apk add --no-cache curl\n",
		"FROM alpine:3.20\nRUN apk update && apk add curl git\n":         "RUN apk add --no-cache curl git\n",
		"FROM alpine:3.20\nRUN apk update \\\n    && apk add curl\n":     "RUN apk add --no-cache curl\n",
		"FROM alpine:3.20\nRUN apk update && apk upgrade && apk add x\n": "RUN apk update && apk upgrade && apk add x && rm -rf /var/cache/apk/*\n",
	} {
		if got := applyOne(t, src, "DF012", ""); !strings.HasSuffix(got, want) {
			t.Errorf("fix for %q:\n%s\nwant suffix %q", src, got, want)
		}
	}
}

func TestYum(t *testing.T) {
	runCases(t, "DF013", []ruleCase{
		{"yum", "FROM centos:7\nRUN yum install -y httpd\n", 1},
		{"dnf cleaned", "FROM fedora:40\nRUN dnf install -y httpd && dnf clean all\n", 0},
		{"microdnf", "FROM ubi9-minimal:9.4\nRUN microdnf install -y jq\n", 1},
	})
	got := applyOne(t, "FROM centos:7\nRUN yum install -y httpd\n", "DF013", "")
	if !strings.Contains(got, "RUN yum install -y httpd && yum clean all && rm -rf /var/cache/yum\n") {
		t.Errorf("got:\n%s", got)
	}
	got = applyOne(t, "FROM fedora:40\nRUN dnf install -y httpd\n", "DF013", "")
	if !strings.Contains(got, "&& dnf clean all\n") {
		t.Errorf("got:\n%s", got)
	}
}

func TestConsecutiveRuns(t *testing.T) {
	runCases(t, "DF014", []ruleCase{
		{"two", "FROM debian:12\nRUN a\nRUN b\n", 1},
		{"separated", "FROM debian:12\nRUN a\nWORKDIR /x\nRUN b\n", 0},
		{"cd first breaks group", "FROM debian:12\nRUN cd /x\nRUN b\n", 0},
		{"cd last is fine", "FROM debian:12\nRUN a\nRUN cd /x && make\n", 1},
		{"exec form", "FROM debian:12\nRUN [\"a\"]\nRUN b\n", 0},
		{"mount flag", "FROM debian:12\nRUN --mount=type=cache,target=/x a\nRUN b\n", 0},
		{"heredoc", "FROM debian:12\nRUN <<EOF\na\nEOF\nRUN b\n", 0},
		{"user setup", "FROM debian:12\nRUN a\nRUN useradd app\n", 0},
		{"two groups", "FROM debian:12\nRUN a\nRUN b\nENV X=1\nRUN c\nRUN d\n", 2},
		{"per stage", "FROM debian:12 AS x\nRUN a\nFROM debian:12\nRUN b\n", 0},
	})
	src := "FROM debian:12\nRUN apt-get update\n# tools we need\nRUN apt-get install -y \\\n      curl \\\n      git\n\nRUN echo done\n"
	got := applyOne(t, src, "DF014", "")
	want := "FROM debian:12\nRUN apt-get update && \\\n    # tools we need\n    apt-get install -y \\\n      curl \\\n      git && \\\n      echo done\n"
	if got != want {
		t.Errorf("merge:\n%s\nwant:\n%s", got, want)
	}
	f, _ := dockerfile.Parse("x", []byte(got))
	if n := len(f.Stages[0].Instructions); n != 1 {
		t.Errorf("merged file has %d instructions", n)
	}
	if cmd := f.Stages[0].Instructions[0].Args[0]; !strings.Contains(cmd, "apt-get update &&") || !strings.Contains(cmd, "git &&") {
		t.Errorf("unexpected merged command %q", cmd)
	}
}

func writeFiles(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestCopyBeforeDeps(t *testing.T) {
	runCases(t, "DF020", []ruleCase{
		{"npm", "FROM node:20\nWORKDIR /app\nCOPY . .\nRUN npm ci\n", 1},
		{"manifest first", "FROM node:20\nWORKDIR /app\nCOPY package*.json ./\nRUN npm ci\nCOPY . .\nRUN npm run build\n", 0},
		{"npm global tool", "FROM node:20\nCOPY . .\nRUN npm install -g pm2\n", 0},
		{"npm add package", "FROM node:20\nCOPY . .\nRUN npm install express\n", 0},
		{"pip explicit packages", "FROM python:3.12\nCOPY . .\nRUN pip install flask\n", 0},
		{"pip local", "FROM python:3.12\nCOPY . .\nRUN pip install .\n", 1},
		{"go", "FROM golang:1.22\nCOPY . .\nRUN go build ./...\n", 1},
		{"go install tool", "FROM golang:1.22\nCOPY . .\nRUN go install golang.org/x/tools/gopls@latest\n", 0},
		{"maven", "FROM maven:3.9\nCOPY . .\nRUN mvn package\n", 1},
		{"gradle", "FROM gradle:8\nCOPY . .\nRUN gradle build\n", 1},
		{"poetry", "FROM python:3.12\nCOPY . .\nRUN poetry install\n", 1},
		{"copy from stage", "FROM node:20\nCOPY --from=x . .\nRUN npm ci\n", 0},
	})

	dir := writeFiles(t, map[string]string{"package.json": "{}", "yarn.lock": "", ".npmrc": ""})
	got := applyOne(t, "FROM node:20\nWORKDIR /app\nCOPY --chown=node:node . .\nRUN yarn install --frozen-lockfile && yarn build\nCMD x\n", "DF020", dir)
	want := "FROM node:20\nWORKDIR /app\nCOPY --chown=node:node package.json yarn.lock .npmrc ./\nRUN yarn install --frozen-lockfile\nCOPY --chown=node:node . .\nRUN yarn build\nCMD x\n"
	if got != want {
		t.Errorf("yarn:\n%s\nwant:\n%s", got, want)
	}

	dir = writeFiles(t, map[string]string{"requirements.txt": "-r reqs/base.txt\nflask\n", "reqs/base.txt": "-c constraints.txt\n", "reqs/constraints.txt": ""})
	got = applyOne(t, "FROM python:3.12\nWORKDIR /srv\nCOPY . .\nRUN pip install -r requirements.txt\n", "DF020", dir)
	want = "FROM python:3.12\nWORKDIR /srv\nCOPY requirements.txt ./\nCOPY reqs/base.txt ./reqs/\nCOPY reqs/constraints.txt ./reqs/\nRUN pip install -r requirements.txt\nCOPY . .\n"
	if got != want {
		t.Errorf("pip:\n%s\nwant:\n%s", got, want)
	}

	dir = writeFiles(t, map[string]string{"go.mod": "module x"})
	got = applyOne(t, "FROM golang:1.22\nWORKDIR /src\nCOPY . .\nRUN go build -o /app .\n", "DF020", dir)
	want = "FROM golang:1.22\nWORKDIR /src\nCOPY go.mod ./\nRUN go mod download\nCOPY . .\nRUN go build -o /app .\n"
	if got != want {
		t.Errorf("go without go.sum:\n%s\nwant:\n%s", got, want)
	}

	dir = writeFiles(t, map[string]string{"pom.xml": "<project/>", "mvnw": "", ".mvn/wrapper/maven-wrapper.properties": ""})
	got = applyOne(t, "FROM eclipse-temurin:21\nWORKDIR /app\nCOPY . .\nRUN ./mvnw -B package\n", "DF020", dir)
	if !strings.Contains(got, "COPY pom.xml mvnw ./\nCOPY .mvn/ ./.mvn/\nRUN ./mvnw -B dependency:go-offline\nCOPY . .\n") {
		t.Errorf("mvnw:\n%s", got)
	}

	// No autofix when it is not provably safe.
	for name, c := range map[string]struct{ src, dir string }{
		"env between copy and install": {"FROM node:20\nCOPY . .\nENV NODE_ENV=production\nRUN npm ci\n", ""},
		"dest differs from workdir":    {"FROM node:20\nCOPY . /app\nWORKDIR /app\nRUN npm ci\n", ""},
		"install not first":            {"FROM node:20\nCOPY . .\nRUN npm run lint && npm ci\n", ""},
		"workspaces":                   {"FROM node:20\nCOPY . .\nRUN npm ci\n", writeFiles(t, map[string]string{"package.json": `{"workspaces":["a"]}`})},
		"editable requirement":         {"FROM python:3.12\nCOPY . .\nRUN pip install -r requirements.txt\n", writeFiles(t, map[string]string{"requirements.txt": "-e .\n"})},
		"maven modules":                {"FROM maven:3.9\nCOPY . .\nRUN mvn package\n", writeFiles(t, map[string]string{"pom.xml": "<modules><module>a</module></modules>"})},
	} {
		fs := byRule(lintSrc(t, c.src, c.dir), "DF020")
		if len(fs) != 1 || len(fs[0].Edits) != 0 {
			t.Errorf("%s: want 1 finding without autofix, got %d findings", name, len(fs))
		}
	}
}

func TestSecrets(t *testing.T) {
	runCases(t, "DF030", []ruleCase{
		{"env token", "FROM a:1\nENV API_TOKEN=abc\n", 1},
		{"env password legacy syntax", "FROM a:1\nENV DB_PASSWORD hunter2\n", 1},
		{"arg no default", "FROM a:1\nARG NPM_TOKEN\n", 1},
		{"global arg", "ARG GITHUB_TOKEN\nFROM a:1\n", 1},
		{"multiple pairs", "FROM a:1\nENV A=1 SECRET_KEY=x STRIPE_KEY=y\n", 2},
		{"password file is fine", "FROM a:1\nENV POSTGRES_PASSWORD_FILE=/run/secrets/pw\n", 0},
		{"gpg key is public", "FROM a:1\nENV GPG_KEY=A035C8C19219BA821ECEA86B64E628F8D684696D\n", 0},
		{"token url", "FROM a:1\nENV TOKEN_URL=https://x\n", 0},
		{"public key", "FROM a:1\nARG SIGNING_PUBLIC_KEY=x\n", 0},
		{"not secret", "FROM a:1\nENV NODE_ENV=production MONKEY=1\n", 0},
		{"secret value", "FROM a:1\nENV CONFIG=" + "gh" + "p_" + strings.Repeat("a", 36) + "\n", 1},
	})
}

func TestAddInsteadOfCopy(t *testing.T) {
	runCases(t, "DF031", []ruleCase{
		{"local", "FROM a:1\nADD app.py /app/\n", 1},
		{"archive", "FROM a:1\nADD rootfs.tar.gz /\n", 0},
		{"url", "FROM a:1\nADD https://example.com/x.sh /x.sh\n", 1},
		{"url with checksum", "FROM a:1\nADD --checksum=sha256:abc https://example.com/x.sh /x.sh\n", 0},
		{"git", "FROM a:1\nADD --keep-git-dir=true https://github.com/a/b.git /src\n", 0},
	})
	got := applyOne(t, "FROM a:1\nADD --chown=1:1 src /app/src\n", "DF031", "")
	if !strings.Contains(got, "COPY --chown=1:1 src /app/src\n") {
		t.Errorf("got:\n%s", got)
	}
	got = applyOne(t, "from a:1\nadd src /src\n", "DF031", "")
	if !strings.Contains(got, "copy src /src\n") {
		t.Errorf("lower-case keyword not preserved:\n%s", got)
	}
	if fs := byRule(lintSrc(t, "FROM a:1\nADD https://example.com/x /x\n", ""), "DF031"); len(fs[0].Edits) != 0 {
		t.Error("remote ADD must not be autofixed")
	}
}

func TestCurlPipe(t *testing.T) {
	runCases(t, "DF032", []ruleCase{
		{"curl sh", "FROM a:1\nRUN curl -fsSL https://x/install.sh | sh\n", 1},
		{"wget bash", "FROM a:1\nRUN wget -qO- https://x | sudo bash -s -- -y\n", 1},
		{"subshell", "FROM a:1\nRUN sh -c \"$(curl -fsSL https://x)\"\n", 1},
		{"process substitution", "FROM a:1\nRUN bash <(curl -s https://x)\n", 1},
		{"download to file", "FROM a:1\nRUN curl -fsSLo /tmp/x https://x && sha256sum -c x.sha256\n", 0},
		{"pipe to tar", "FROM a:1\nRUN curl -fsSL https://x.tgz | tar xz\n", 0},
	})
}

func TestHealthcheck(t *testing.T) {
	runCases(t, "DF040", []ruleCase{
		{"missing", "FROM a:1\nCMD [\"x\"]\n", 1},
		{"present", "FROM a:1\nHEALTHCHECK CMD x\nCMD [\"x\"]\n", 0},
		{"disabled explicitly", "FROM a:1\nHEALTHCHECK NONE\nCMD x\n", 0},
		{"inherited", "FROM a:1 AS base\nHEALTHCHECK CMD x\nFROM base\nCMD x\n", 0},
		{"no process", "FROM a:1\nCOPY x /x\n", 0},
	})
}

func TestDockerignore(t *testing.T) {
	src := "FROM node:20\nCOPY . .\n"
	if fs := byRule(lintSrc(t, src, t.TempDir()), "DF041"); len(fs) != 1 {
		t.Errorf("missing .dockerignore: got %d findings", len(fs))
	}
	if fs := byRule(lintSrc(t, "FROM node:20\nRUN echo\n", t.TempDir()), "DF041"); len(fs) != 0 {
		t.Error("no context copy: .dockerignore is irrelevant")
	}
	if fs := byRule(lintSrc(t, src, ""), "DF041"); len(fs) != 0 {
		t.Error("unknown context must not be reported")
	}

	for ignore, want := range map[string]int{
		".git\nnode_modules\n":       0,
		"**/.git\n**/node_modules\n": 0,
		".git\n":                     1,
		"node_modules\n":             1,
		"*\n!src\n":                  0,
		"# comment\n":                1,
	} {
		dir := writeFiles(t, map[string]string{".dockerignore": ignore})
		if fs := byRule(lintSrc(t, src, dir), "DF042"); len(fs) != want {
			t.Errorf(".dockerignore %q: got %d findings, want %d", ignore, len(fs), want)
		}
	}
	// node_modules only matters for Node projects
	dir := writeFiles(t, map[string]string{".dockerignore": ".git\n"})
	if fs := byRule(lintSrc(t, "FROM golang:1.22\nCOPY . .\n", dir), "DF042"); len(fs) != 0 {
		t.Errorf("go project: unexpected %v", fs)
	}
}

func TestSingleStage(t *testing.T) {
	runCases(t, "DF050", []ruleCase{
		{"go", "FROM golang:1.22\nCOPY . .\nRUN go build -o /app .\nCMD [\"/app\"]\n", 1},
		{"multi-stage", "FROM golang:1.22 AS b\nRUN go build -o /app .\nFROM scratch\nCOPY --from=b /app /app\n", 0},
		{"interpreted", "FROM python:3.12\nCOPY . .\nRUN pip install -r requirements.txt\n", 0},
		{"rust", "FROM rust:1.79\nCOPY . .\nRUN cargo build --release\nCMD [\"./target/release/app\"]\n", 1},
		{"dotnet", "FROM mcr.microsoft.com/dotnet/sdk:8.0\nCOPY . .\nRUN dotnet publish -c Release -o out\nENTRYPOINT [\"dotnet\", \"out/app.dll\"]\n", 1},
		{"gradle", "FROM gradle:8-jdk17\nCOPY . .\nRUN gradle bootJar\nCMD java -jar build/libs/app.jar\n", 1},
	})

	check := func(src string, wants ...string) Finding {
		t.Helper()
		fs := byRule(lintSrc(t, src, ""), "DF050")
		if len(fs) != 1 {
			t.Fatalf("want 1 DF050 finding for %q", src)
		}
		for _, w := range wants {
			if !strings.Contains(fs[0].Suggestion, w) {
				t.Errorf("suggestion missing %q:\n%s", w, fs[0].Suggestion)
			}
		}
		if _, err := dockerfile.Parse("s", []byte(fs[0].Suggestion)); err != nil {
			t.Errorf("suggestion does not parse: %v", err)
		}
		return fs[0]
	}

	fd := check("FROM golang:1.22\nWORKDIR /src\nCOPY . .\nRUN CGO_ENABLED=0 go build -o server .\nEXPOSE 8080\nCMD ./server --port 8080\n",
		"FROM golang:1.22 AS build",
		"FROM gcr.io/distroless/static-debian12:nonroot",
		"COPY --from=build /src/server /src/server",
		`CMD ["./server", "--port", "8080"]`)
	if fd.Fixable() != UnsafeFix {
		t.Error("multi-stage rewrite must be an unsafe fix")
	}
	check("FROM golang:1.22-alpine\nCOPY . .\nRUN go build -o /bin/app .\nENTRYPOINT [\"/bin/app\"]\n", "FROM alpine:3.20")
	check("FROM rust:1.79\nWORKDIR /app\nCOPY . .\nRUN cargo build --release\nCMD [\"./target/release/app\"]\n",
		"FROM gcr.io/distroless/cc-debian12:nonroot", "COPY --from=build /app/target/release/app /app/target/release/app")
	check("FROM mcr.microsoft.com/dotnet/sdk:8.0\nWORKDIR /src\nCOPY . .\nRUN dotnet publish -c Release -o /out\nENTRYPOINT [\"dotnet\", \"/out/app.dll\"]\n",
		"FROM mcr.microsoft.com/dotnet/aspnet:8.0", "COPY --from=build /out /out", "USER app")
	check("FROM maven:3.8.6-openjdk-11\nWORKDIR /app\nCOPY . .\nRUN mvn package\nCMD java -jar target/*.jar\n",
		"FROM eclipse-temurin:11-jre", "COPY --from=build /app/target/*.jar /app/target/")
	// shell needed: falls back from distroless
	check("FROM golang:1.22\nCOPY . .\nRUN go build -o /app .\nCMD /app --name=$HOSTNAME\n", "FROM debian:12-slim")

	// Unknown artifact: suggestion with a TODO, but no autofix.
	fd = check("FROM golang:1.22\nCOPY . .\nRUN go build ./...\n", "TODO")
	if len(fd.Edits) != 0 {
		t.Error("incomplete rewrite must not be autofixable")
	}
}

func TestInlineIgnore(t *testing.T) {
	src := "# dockfix-ignore DF002, DF003\nFROM ubuntu\n# dockfix-ignore\nRUN apt-get install -y curl\nRUN echo\n"
	fs := lintSrc(t, src, "")
	for _, id := range []string{"DF002", "DF003", "DF010", "DF011", "DF014"} {
		if len(byRule(fs, id)) != 0 {
			t.Errorf("%s should be ignored", id)
		}
	}
	if len(byRule(fs, "DF001")) != 1 {
		t.Error("DF001 is not ignored and should be reported")
	}
	fs = lintSrc(t, "FROM ubuntu\n# dockfix-ignore-file root-user\nCMD x\n", "")
	if len(byRule(fs, "DF001")) != 0 || len(byRule(fs, "DF002")) != 1 {
		t.Error("file-level ignore by rule name failed")
	}
}

func TestSettings(t *testing.T) {
	f, _ := dockerfile.Parse("Dockerfile", []byte("FROM ubuntu\nCMD x\n"))
	fs := Lint(&Context{File: f}, Settings{
		Disabled: map[string]bool{"DF001": true},
		Severity: map[string]Severity{"DF002": Error},
	})
	if len(byRule(fs, "DF001")) != 0 {
		t.Error("disabled rule reported")
	}
	if got := byRule(fs, "DF002"); len(got) != 1 || got[0].Severity != Error {
		t.Error("severity override not applied")
	}
}

func TestEscapeDirectiveDisablesEdits(t *testing.T) {
	src := "# escape=`\nFROM debian:12\nRUN apt-get update && apt-get install -y curl\nADD x /x\n"
	for _, fd := range lintSrc(t, src, "") {
		if len(fd.Edits) > 0 {
			t.Errorf("%s produced edits despite a non-default escape character", fd.Rule.ID)
		}
	}
}

func TestSeverityParsing(t *testing.T) {
	for in, want := range map[string]Severity{"error": Error, "WARN": Warning, "info": Info, "note": Info} {
		if got, err := ParseSeverity(in); err != nil || got != want {
			t.Errorf("ParseSeverity(%q) = %v, %v", in, got, err)
		}
	}
	if _, err := ParseSeverity("fatal"); err == nil {
		t.Error("expected error")
	}
}
