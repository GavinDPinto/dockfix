package fixer

import (
	"reflect"
	"strings"
	"testing"

	"github.com/GavinDPinto/dockfix/internal/rules"
)

func TestApplyEdits(t *testing.T) {
	lines := []string{"1", "2", "3", "4"}
	got := ApplyEdits(lines, []rules.Edit{
		{Start: 2, End: 3, Lines: []string{"x"}},   // replace 2-3
		{Start: 1, End: 0, Lines: []string{"top"}}, // insert before 1
		{Start: 5, End: 4, Lines: []string{"end"}}, // append
		{Start: 4, End: 4, Lines: nil},             // delete 4
	})
	want := []string{"top", "1", "x", "end"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if !reflect.DeepEqual(lines, []string{"1", "2", "3", "4"}) {
		t.Error("input modified")
	}
}

func TestFixComposesAcrossPasses(t *testing.T) {
	src := "FROM debian:12\nRUN apt-get update\nRUN apt-get install -y curl\nCMD [\"curl\"]\n"
	res, err := Fix("Dockerfile", []byte(src), Options{})
	if err != nil {
		t.Fatal(err)
	}
	want := "FROM debian:12\nRUN apt-get update && \\\n    apt-get install -y curl && \\\n    rm -rf /var/lib/apt/lists/*\n" +
		"RUN groupadd --system app && useradd --system --gid app --create-home app\nUSER app\nCMD [\"curl\"]\n"
	if string(res.Fixed) != want {
		t.Errorf("got:\n%s\nwant:\n%s", res.Fixed, want)
	}
	if !res.Changed() || len(res.Applied) != 3 {
		t.Errorf("applied = %d", len(res.Applied))
	}
}

func TestFixPreservesCRLFAndNoop(t *testing.T) {
	src := "FROM debian:12\r\nADD a /a\r\nUSER app\r\n"
	res, err := Fix("Dockerfile", []byte(src), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if string(res.Fixed) != "FROM debian:12\r\nCOPY a /a\r\nUSER app\r\n" {
		t.Errorf("got %q", res.Fixed)
	}
	clean := "FROM debian:12@sha256:abc\nUSER app\n"
	res, _ = Fix("Dockerfile", []byte(clean), Options{})
	if res.Changed() || string(res.Fixed) != clean {
		t.Error("clean file should be unchanged")
	}
}

func TestUnsafeOnlyWhenRequested(t *testing.T) {
	src := "FROM debian:12\nRUN apt-get install -y curl && rm -rf /var/lib/apt/lists/*\nUSER app\n"
	res, _ := Fix("Dockerfile", []byte(src), Options{})
	if res.Changed() {
		t.Errorf("safe mode applied an unsafe fix:\n%s", res.Fixed)
	}
	res, _ = Fix("Dockerfile", []byte(src), Options{Unsafe: true})
	if !strings.Contains(string(res.Fixed), "--no-install-recommends") {
		t.Errorf("unsafe fix not applied:\n%s", res.Fixed)
	}
}

func TestSettingsRespected(t *testing.T) {
	src := "FROM debian:12\nADD a /a\n"
	res, _ := Fix("Dockerfile", []byte(src), Options{Settings: rules.Settings{Disabled: map[string]bool{"DF031": true, "DF001": true}}})
	if res.Changed() {
		t.Errorf("disabled rules were fixed:\n%s", res.Fixed)
	}
}

func TestParseError(t *testing.T) {
	if _, err := Fix("Dockerfile", []byte("RUN x\n"), Options{}); err == nil {
		t.Error("expected parse error")
	}
}
