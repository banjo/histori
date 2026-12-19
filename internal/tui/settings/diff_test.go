package settings

import (
	"strings"
	"testing"
)

func TestDiff(t *testing.T) {
	before := "a\nb\nc\nd\ne\nf\ng\nh\ni\nj\nk\n"
	after := "a\nB\nc\nd\ne\nf\ng\nh\ni\nj\nk\nl\n"
	want := `--- config.toml
+++ config.toml
@@ -1,5 +1,5 @@
 a
-b
+B
 c
 d
 e
@@ -9,3 +9,4 @@
 i
 j
 k
+l
`
	if got := Diff("config.toml", before, after); got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
	if Diff("x", "same\n", "same\n") != "" {
		t.Fatal("equal texts differ")
	}
	got := Diff("config.toml", "", "host_name = \"box\"\n")
	if !strings.Contains(got, "@@ -0,0 +1 @@\n+host_name = \"box\"\n") {
		t.Fatalf("new file:\n%s", got)
	}
	// Changes close together share one hunk.
	got = Diff("c", "1\n2\n3\n4\n5\n", "1\nX\n3\nY\n5\n")
	if strings.Count(got, "@@ ") != 1 {
		t.Fatalf("one hunk expected:\n%s", got)
	}
}
