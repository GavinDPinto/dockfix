package diff

import "testing"

func TestUnified(t *testing.T) {
	a := Lines("a\nb\nc\nd\ne\nf\ng\nh\ni\nj\n")
	b := Lines("a\nB\nc\nd\ne\nf\ng\nh\ni\nj\nk\n")
	got := Unified("a/x", "b/x", a, b, 1)
	want := "--- a/x\n+++ b/x\n@@ -1,3 +1,3 @@\n a\n-b\n+B\n c\n@@ -10 +10,2 @@\n j\n+k\n"
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	if Unified("a", "b", a, a, 3) != "" {
		t.Error("equal inputs should produce no diff")
	}
}

func TestUnifiedFromEmpty(t *testing.T) {
	got := Unified("a", "b", nil, []string{"x"}, 3)
	if want := "--- a\n+++ b\n@@ -0,0 +1 @@\n+x\n"; got != want {
		t.Errorf("got:\n%q\nwant:\n%q", got, want)
	}
}

func TestDeletionsBeforeInsertions(t *testing.T) {
	got := Unified("a", "b", []string{"x", "1", "2", "y"}, []string{"x", "3", "y"}, 3)
	want := "--- a\n+++ b\n@@ -1,4 +1,3 @@\n x\n-1\n-2\n+3\n y\n"
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}
