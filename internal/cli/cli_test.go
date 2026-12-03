package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mustDo(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// copyFixture copies a fixture directory into a temp dir and returns the
// path of its Dockerfile.
func copyFixture(t *testing.T, name string) string {
	t.Helper()
	src := filepath.Join("testdata", "fixtures", name)
	dst := t.TempDir()
	err := filepath.Walk(src, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, info.Mode().Perm())
	})
	if err != nil {
		t.Fatal(err)
	}
	// keep config discovery inside the temp dir
	mustDo(t, os.Mkdir(filepath.Join(dst, ".git"), 0o755))
	return filepath.Join(dst, "Dockerfile")
}

func TestFixWrite(t *testing.T) {
	path := copyFixture(t, "node")
	out, _, code := run(t, "", "fix", "--write", "--color", "never", path)
	if code != ExitOK {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if !strings.Contains(out, "+USER node") || !strings.Contains(out, "✔ wrote") {
		t.Errorf("unexpected output:\n%s", out)
	}
	got, _ := os.ReadFile(path)
	want, _ := os.ReadFile(filepath.Join("testdata", "golden", "node.fixed"))
	if string(got) != string(want) {
		t.Errorf("written file differs from golden:\n%s", got)
	}
	out, _, _ = run(t, "", "fix", "--write", "--color", "never", path)
	if !strings.Contains(out, "nothing to fix automatically") {
		t.Errorf("second run should be a no-op:\n%s", out)
	}
}

func TestFixInteractiveConfirm(t *testing.T) {
	path := copyFixture(t, "python")
	before, _ := os.ReadFile(path)
	yes := true
	var out strings.Builder
	app := &App{Version: "test", Stdin: strings.NewReader("n\n"), Stdout: &out, Stderr: &out, Interactive: &yes}
	if code := app.Run([]string{"fix", "--write", path}); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) || !strings.Contains(out.String(), "Skipped") {
		t.Errorf("answering n must not write\n%s", out.String())
	}

	out.Reset()
	app.Stdin = strings.NewReader("y\n")
	app.Run([]string{"fix", "--write", path})
	after, _ = os.ReadFile(path)
	if string(before) == string(after) {
		t.Error("answering y should write")
	}
}

func TestFixCheck(t *testing.T) {
	if _, _, code := run(t, "", "fix", "--check", fixturePath("terrible")); code != ExitFindings {
		t.Errorf("--check with fixes: exit %d", code)
	}
	if _, _, code := run(t, "", "fix", "--check", fixturePath("clean")); code != ExitOK {
		t.Errorf("--check clean: exit %d", code)
	}
	if _, _, code := run(t, "", "fix", "--check", "--write", fixturePath("clean")); code != ExitError {
		t.Errorf("--check --write should be a usage error")
	}
}

func TestFixStdin(t *testing.T) {
	out, stderr, code := run(t, "FROM debian:12\nADD a /a\nUSER app\n", "fix", "-")
	if code != ExitOK || out != "FROM debian:12\nCOPY a /a\nUSER app\n" {
		t.Errorf("exit %d, stdout:\n%s", code, out)
	}
	if !strings.Contains(stderr, "DF031") {
		t.Errorf("stderr should list applied fixes: %s", stderr)
	}
}

func TestLintStdinAndFailOn(t *testing.T) {
	src := "FROM debian:12@sha256:abc\nUSER app\nCMD x\n" // only DF040 (info)
	if _, _, code := run(t, src, "lint", "-"); code != ExitOK {
		t.Errorf("info finding with default fail-on: exit %d", code)
	}
	if _, _, code := run(t, src, "lint", "--fail-on", "info", "-"); code != ExitFindings {
		t.Errorf("--fail-on info: exit %d", code)
	}
	if _, _, code := run(t, "", "lint", "--fail-on", "none", fixturePath("terrible")); code != ExitOK {
		t.Errorf("--fail-on none: exit %d", code)
	}
	out, _, _ := run(t, src, "lint", "--color", "never", "-")
	if !strings.Contains(out, "<stdin>") {
		t.Errorf("stdin should be shown as <stdin>:\n%s", out)
	}
}

func TestConfigFile(t *testing.T) {
	path := copyFixture(t, "terrible")
	cfg := filepath.Join(filepath.Dir(path), ".dockfix.yaml")
	mustDo(t, os.WriteFile(cfg, []byte("disable: [DF003, DF040]\nrules:\n  DF030: { severity: warning }\nfail-on: error\n"), 0o644))

	out, _, code := run(t, "", "lint", "--color", "never", path)
	if code != ExitOK {
		t.Errorf("no errors left with fail-on error: exit %d", code)
	}
	if strings.Contains(out, "DF003") || strings.Contains(out, "DF040") {
		t.Errorf("disabled rules reported:\n%s", out)
	}
	if !strings.Contains(out, "warning  DF030") {
		t.Errorf("severity override not applied:\n%s", out)
	}
	_, _, code = run(t, "", "lint", "--no-config", path)
	if code != ExitFindings {
		t.Errorf("--no-config should ignore the config: exit %d", code)
	}

	mustDo(t, os.WriteFile(cfg, []byte("disable: [DF999]\n"), 0o644))
	_, stderr, code := run(t, "", "lint", path)
	if code != ExitError || !strings.Contains(stderr, "unknown rule") {
		t.Errorf("bad config: exit %d, %s", code, stderr)
	}
}

func TestDirectoryTargets(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"Dockerfile", "Dockerfile.dev", "api.Dockerfile", "Dockerfile.dockerignore", "README.md"} {
		mustDo(t, os.WriteFile(filepath.Join(dir, n), []byte("FROM a:1@sha256:x\nUSER app\n"), 0o644))
	}
	got, err := resolveTargets([]string{dir})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Errorf("targets = %v", got)
	}
	if _, _, code := run(t, "", "lint", t.TempDir()); code != ExitError {
		t.Errorf("empty dir should be an error, got %d", code)
	}
}

func TestOutputFileAndFormats(t *testing.T) {
	out := filepath.Join(t.TempDir(), "r.sarif")
	_, stderr, code := run(t, "", "lint", "--format", "sarif", "-o", out, fixturePath("go"))
	if code != ExitFindings || !strings.Contains(stderr, "wrote") {
		t.Errorf("exit %d: %s", code, stderr)
	}
	b, _ := os.ReadFile(out)
	checkSARIF(t, string(b))
	if _, _, code := run(t, "", "lint", "--format", "xml", fixturePath("go")); code != ExitError {
		t.Error("unknown format should be a usage error")
	}
}

func TestColorOutput(t *testing.T) {
	out, _, _ := run(t, "", "lint", "--color", "always", fixturePath("go"))
	if !strings.Contains(out, "\x1b[") {
		t.Error("--color always should emit ANSI codes")
	}
	out, _, _ = run(t, "", "lint", fixturePath("go"))
	if strings.Contains(out, "\x1b[") {
		t.Error("auto color must be off for non-terminals")
	}
}

func TestRulesAndExplain(t *testing.T) {
	out, _, code := run(t, "", "rules")
	if code != ExitOK || !strings.Contains(out, "DF050") {
		t.Errorf("rules: %d\n%s", code, out)
	}
	out, _, code = run(t, "", "explain", "copy-before-deps")
	if code != ExitOK || !strings.Contains(out, "DF020") || !strings.Contains(out, "Why:") {
		t.Errorf("explain: %d\n%s", code, out)
	}
	if _, _, code := run(t, "", "explain", "DF999"); code != ExitError {
		t.Error("unknown rule should fail")
	}
	out, _, _ = run(t, "", "version")
	if strings.TrimSpace(out) != "dockfix test" {
		t.Errorf("version = %q", out)
	}
}
