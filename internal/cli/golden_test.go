package cli

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/GavinDPinto/dockfix/internal/dockerfile"
	"github.com/GavinDPinto/dockfix/internal/fixer"
	"github.com/GavinDPinto/dockfix/internal/rules"
)

var update = flag.Bool("update", false, "rewrite golden files in testdata/golden")

// Tests run from the repository root so paths in golden output are stable.
func TestMain(m *testing.M) {
	flag.Parse()
	if err := os.Chdir(filepath.Join("..", "..")); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}

var fixtures = []string{"node", "python", "go", "java", "terrible", "clean"}

func run(t *testing.T, stdin string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	var out, errb bytes.Buffer
	no := false
	app := &App{Version: "test", Stdin: strings.NewReader(stdin), Stdout: &out, Stderr: &errb, Interactive: &no}
	code = app.Run(args)
	return out.String(), errb.String(), code
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", "golden", name)
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("missing golden file %s (run `make golden`): %v", path, err)
	}
	if string(want) != got {
		t.Errorf("%s differs from golden file (run `make golden` to update)\n--- want\n%s\n--- got\n%s", path, want, got)
	}
}

func fixturePath(name string) string {
	return filepath.Join("testdata", "fixtures", name, "Dockerfile")
}

func TestGoldenLint(t *testing.T) {
	for _, name := range fixtures {
		t.Run(name, func(t *testing.T) {
			wantCode := ExitFindings
			if name == "clean" {
				wantCode = ExitOK
			}
			out, stderr, code := run(t, "", "lint", "--no-config", "--color", "never", fixturePath(name))
			if code != wantCode {
				t.Fatalf("lint exit code = %d, want %d\n%s%s", code, wantCode, out, stderr)
			}
			golden(t, name+".lint.txt", out)

			out, _, code = run(t, "", "lint", "--no-config", "--format", "json", fixturePath(name))
			if code != wantCode {
				t.Fatalf("json exit code = %d, want %d", code, wantCode)
			}
			if !json.Valid([]byte(out)) {
				t.Fatalf("invalid JSON output:\n%s", out)
			}
			golden(t, name+".lint.json", out)

			out, _, _ = run(t, "", "lint", "--no-config", "--format", "sarif", fixturePath(name))
			checkSARIF(t, out)
			golden(t, name+".lint.sarif", out)
		})
	}
}

func TestGoldenLintExplain(t *testing.T) {
	out, _, _ := run(t, "", "lint", "--no-config", "--color", "never", "--explain", fixturePath("terrible"))
	golden(t, "terrible.lint-explain.txt", out)
}

func TestGoldenFix(t *testing.T) {
	for _, name := range fixtures {
		t.Run(name, func(t *testing.T) {
			// Dry run prints the diff and changes nothing.
			before, _ := os.ReadFile(fixturePath(name))
			out, stderr, code := run(t, "", "fix", "--no-config", "--color", "never", fixturePath(name))
			if code != ExitOK {
				t.Fatalf("fix exit code = %d\n%s%s", code, out, stderr)
			}
			golden(t, name+".fix.txt", out)
			after, _ := os.ReadFile(fixturePath(name))
			if !bytes.Equal(before, after) {
				t.Fatal("fix without --write modified the fixture")
			}

			for _, unsafe := range []bool{false, true} {
				suffix := ".fixed"
				if unsafe {
					suffix = ".fixed-unsafe"
				}
				fixed := fixContent(t, name, before, unsafe)
				golden(t, name+suffix, string(fixed))
				assertIdempotent(t, name, fixed, unsafe)
			}
		})
	}
}

func fixContent(t *testing.T, name string, content []byte, unsafe bool) []byte {
	t.Helper()
	res, err := fixer.Fix(fixturePath(name), content, fixer.Options{
		Unsafe:     unsafe,
		ContextDir: filepath.Dir(fixturePath(name)),
	})
	if err != nil {
		t.Fatal(err)
	}
	return res.Fixed
}

// Fixed output must parse, and fixing it again must change nothing.
func assertIdempotent(t *testing.T, name string, fixed []byte, unsafe bool) {
	t.Helper()
	f, err := dockerfile.Parse("fixed", fixed)
	if err != nil {
		t.Fatalf("fixed output does not parse: %v", err)
	}
	again := fixContent(t, name, fixed, unsafe)
	if !bytes.Equal(again, fixed) {
		t.Errorf("fix is not idempotent (unsafe=%v)\n--- first\n%s\n--- second\n%s", unsafe, fixed, again)
	}
	for _, fd := range rules.Lint(&rules.Context{File: f, Dir: filepath.Dir(fixturePath(name))}, rules.Settings{}) {
		if fd.Fixable() == rules.SafeFix || unsafe && fd.Fixable() == rules.UnsafeFix {
			t.Errorf("fixable finding left after fix: %s line %d: %s", fd.Rule.ID, fd.Line, fd.Message)
		}
	}
}

func checkSARIF(t *testing.T, out string) {
	t.Helper()
	var log struct {
		Version string `json:"version"`
		Runs    []struct {
			Tool struct {
				Driver struct {
					Rules []struct {
						ID string `json:"id"`
					} `json:"rules"`
				} `json:"driver"`
			} `json:"tool"`
			Results []struct {
				RuleID    string `json:"ruleId"`
				RuleIndex int    `json:"ruleIndex"`
				Level     string `json:"level"`
				Locations []struct {
					PhysicalLocation struct {
						Region struct {
							StartLine int `json:"startLine"`
						} `json:"region"`
					} `json:"physicalLocation"`
				} `json:"locations"`
			} `json:"results"`
		} `json:"runs"`
	}
	if err := json.Unmarshal([]byte(out), &log); err != nil {
		t.Fatalf("invalid SARIF JSON: %v", err)
	}
	if log.Version != "2.1.0" || len(log.Runs) != 1 {
		t.Fatalf("unexpected SARIF envelope: version=%q runs=%d", log.Version, len(log.Runs))
	}
	r := log.Runs[0]
	for _, res := range r.Results {
		if res.RuleIndex >= len(r.Tool.Driver.Rules) || r.Tool.Driver.Rules[res.RuleIndex].ID != res.RuleID {
			t.Errorf("result %s has wrong ruleIndex %d", res.RuleID, res.RuleIndex)
		}
		switch res.Level {
		case "error", "warning", "note":
		default:
			t.Errorf("invalid SARIF level %q", res.Level)
		}
		if len(res.Locations) != 1 || res.Locations[0].PhysicalLocation.Region.StartLine < 1 {
			t.Errorf("result %s has invalid location", res.RuleID)
		}
	}
}

func TestDocsRulesUpToDate(t *testing.T) {
	path := filepath.Join("docs", "rules.md")
	got := RulesMarkdown()
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil || string(want) != got {
		t.Errorf("docs/rules.md is out of date; run `make golden`")
	}
}
