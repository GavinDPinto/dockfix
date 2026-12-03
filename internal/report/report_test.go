package report

import (
	"reflect"
	"strings"
	"testing"
)

func TestWrapKeepsCodeSpans(t *testing.T) {
	got := wrap("use `RUN --mount=type=secret,id=x cmd` at build time", 12)
	want := []string{"use", "`RUN --mount=type=secret,id=x cmd`", "at build", "time"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("wrap = %q", got)
	}
}

func TestSummaryLine(t *testing.T) {
	var b strings.Builder
	Text(&b, []FileResult{{Path: "Dockerfile"}}, TextOptions{})
	if b.String() != "✔ No problems found (1 file checked)\n" {
		t.Errorf("got %q", b.String())
	}
}
