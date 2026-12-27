package converge

import (
	"reflect"
	"strings"
	"testing"
)

func mustChanges(t *testing.T, diff string) Changes {
	t.Helper()
	ch, err := ChangesFromDiff(diff)
	if err != nil {
		t.Fatal(err)
	}
	return ch
}

func TestChangesFromDiffZeroContext(t *testing.T) {
	diff := strings.Join([]string{
		"diff --git a/src/a.ts b/src/a.ts",
		"index 1..2 100644",
		"--- a/src/a.ts",
		"+++ b/src/a.ts",
		"@@ -2 +2 @@",
		"-line two",
		"+line 2",
		"@@ -5,2 +4,0 @@", // pure deletion after new line 4
		"-gone",
		"--- this removed line starts with two dashes",
		"@@ -9,0 +10,2 @@",
		"+added",
		"+added too",
		`\ No newline at end of file`,
		"diff --git a/new.ts b/new.ts",
		"new file mode 100644",
		"--- /dev/null",
		"+++ b/new.ts\t2026-12-07",
		"@@ -0,0 +1,2 @@",
		"+a",
		"+b",
		"diff --git a/old.ts b/old.ts",
		"deleted file mode 100644",
		"--- a/old.ts",
		"+++ /dev/null",
		"@@ -1,2 +0,0 @@",
		"-a",
		"-b",
		"diff --git a/img.png b/img.png",
		"Binary files a/img.png and b/img.png differ",
		"diff --git a/gone.png b/gone.png",
		"Binary files a/gone.png and /dev/null differ",
		"diff --git a/top.ts b/top.ts",
		"--- a/top.ts",
		"+++ b/top.ts",
		"@@ -1 +0,0 @@",
		"-first",
	}, "\n")
	ch := mustChanges(t, diff)
	wantFiles := []string{"gone.png", "img.png", "new.ts", "old.ts", "src/a.ts", "top.ts"}
	if !reflect.DeepEqual(ch.Changed, wantFiles) {
		t.Errorf("Changed=%v", ch.Changed)
	}
	want := map[string][]LineRange{
		"src/a.ts": {{2, 2}, {4, 5}, {10, 11}},
		"new.ts":   {{1, 2}},
		"top.ts":   {{1, 1}},
	}
	if !reflect.DeepEqual(ch.Lines, want) {
		t.Errorf("Lines=%v", ch.Lines)
	}
}

func TestChangesFromDiffWithContext(t *testing.T) {
	diff := strings.Join([]string{
		"--- a/f.ts",
		"+++ b/f.ts",
		"@@ -1,8 +1,7 @@",
		" one",
		"-two",
		" three",
		" four",
		"-five",
		"+FIVE",
		"+FIVE-B",
		" six",
		"-seven",
		" eight",
		"trailing text ends the hunk",
	}, "\r\n")
	ch := mustChanges(t, diff)
	// deletion of "two": lines 1 and 2 around it; FIVE at 4-5; deletion of
	// "seven": lines 6 and 7 around it.
	want := map[string][]LineRange{"f.ts": {{1, 2}, {4, 7}}}
	if !reflect.DeepEqual(ch.Lines, want) || !reflect.DeepEqual(ch.Changed, []string{"f.ts"}) {
		t.Errorf("got %v %v", ch.Changed, ch.Lines)
	}
}

func TestChangesFromDiffErrors(t *testing.T) {
	if _, err := ChangesFromDiff("--- a/x\n+++ b/x\n@@ broken @@\n"); err == nil {
		t.Error("malformed hunk header accepted")
	}
	if _, err := ChangesFromDiff("@@ -1 +1 @@\n-a\n+b\n"); err == nil {
		t.Error("hunk without a file header accepted")
	}
	// A hunk that promises more lines than it has ends at the next header.
	short := mustChanges(t, "--- a/x\n+++ b/x\n@@ -1,5 +1,5 @@\n-a\n+b\ndiff --git a/y b/y\n--- a/y\n+++ b/y\n@@ -1 +1 @@\n-c\n+d\n")
	if !reflect.DeepEqual(short.Lines, map[string][]LineRange{"x": {{1, 1}}, "y": {{1, 1}}}) {
		t.Errorf("short hunk: %v", short.Lines)
	}
	ch := mustChanges(t, "")
	if len(ch.Changed) != 0 || len(ch.Lines) != 0 {
		t.Errorf("empty diff: %+v", ch)
	}
}

func TestOnChangedLines(t *testing.T) {
	lines := map[string][]LineRange{"src/a.ts": {{5, 7}}}
	cases := []struct {
		ev   []Evidence
		want bool
	}{
		{[]Evidence{fileEv("src/a.ts", 7, 9, "x")}, true},
		{[]Evidence{fileEv("src/a.ts", 4, 0, "x")}, false}, // EndLine 0 means one line
		{[]Evidence{fileEv("src/a.ts", 6, 0, "x")}, true},
		{[]Evidence{fileEv("src/a.ts", 1, 4, "x")}, false}, // same file, untouched lines
		{[]Evidence{fileEv("./src/a.ts", 5, 5, "x")}, true},
		{[]Evidence{fileEv("../a.ts", 5, 5, "x")}, false},
		{[]Evidence{{Kind: EvidenceArtifactSection, Section: "src/a.ts"}}, false},
		{nil, false},
	}
	for i, tc := range cases {
		if got := OnChangedLines(tc.ev, lines); got != tc.want {
			t.Errorf("case %d: %v", i, got)
		}
	}
}

func TestPatchFiles(t *testing.T) {
	p := "--- a/x.ts\n+++ b/x.ts\n@@ -1 +1 @@\n-a\n+b\n--- /dev/null\n+++ b/y.ts\n@@ -0,0 +1 @@\n+c\n--- a/z.ts\n+++ b/w.ts\n"
	if got := PatchFiles(p); !reflect.DeepEqual(got, []string{"x.ts", "y.ts", "z.ts", "w.ts"}) {
		t.Errorf("PatchFiles=%v", got)
	}
	if got := PatchFiles("no diff here"); got != nil {
		t.Errorf("PatchFiles(no diff)=%v", got)
	}
}

func TestSplitHunks(t *testing.T) {
	two := strings.Join([]string{
		"diff --git a/a.ts b/a.ts",
		"index 1..2 100644",
		"--- a/a.ts",
		"+++ b/a.ts",
		"@@ -1,2 +1,2 @@",
		" keep",
		"--- removed line that starts with two dashes",
		"+new",
		"@@ -10 +10 @@",
		"-x",
		"+y",
		"diff --git a/b.ts b/b.ts",
		"--- a/b.ts",
		"+++ b/b.ts",
		"@@ -3 +3 @@",
		"-p",
		"+q",
	}, "\n")
	hs := SplitHunks(two)
	if len(hs) != 3 {
		t.Fatalf("got %d hunks: %q", len(hs), hs)
	}
	if !strings.HasPrefix(hs[0], "diff --git a/a.ts b/a.ts\nindex 1..2 100644\n--- a/a.ts\n+++ b/a.ts\n@@ -1,2 +1,2 @@\n") ||
		!strings.Contains(hs[0], "--- removed line") {
		t.Errorf("hunk 1 = %q", hs[0])
	}
	if !strings.HasPrefix(hs[1], "diff --git a/a.ts b/a.ts\n") || !strings.HasSuffix(hs[1], "@@ -10 +10 @@\n-x\n+y\n") {
		t.Errorf("hunk 2 = %q", hs[1])
	}
	if !strings.HasPrefix(hs[2], "diff --git a/b.ts b/b.ts\n--- a/b.ts\n") {
		t.Errorf("hunk 3 = %q", hs[2])
	}
	plain := "--- a/x\n+++ b/x\n@@ -1 +1 @@\n-a\n+b\n--- a/y\n+++ b/y\n@@ -1 +1 @@\n-c\n+d\n"
	ps := SplitHunks(plain)
	if len(ps) != 2 || !strings.HasPrefix(ps[1], "--- a/y\n+++ b/y\n") {
		t.Errorf("plain = %q", ps)
	}
	one := SplitHunks("--- a/x\n+++ b/x\n@@ -1 +1 @@\n-a\n+b\n")
	if len(one) != 1 {
		t.Errorf("one = %q", one)
	}
	if got := SplitHunks(""); len(got) != 0 {
		t.Errorf("empty = %q", got)
	}
	if headerOpen(nil) || headerOpen([]string{"--- a/x"}) || !headerOpen([]string{"diff --git a/x b/x"}) {
		t.Error("headerOpen")
	}
}
