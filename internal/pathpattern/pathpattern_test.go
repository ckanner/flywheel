package pathpattern

import (
	"path"
	"strings"
	"testing"
)

func TestGlobForms(t *testing.T) {
	cases := []struct {
		pattern, path string
		want          bool
	}{
		{"tests/**", "tests/a.ts", true},
		{"tests/**", "tests/x/y/a.ts", true},
		{"tests/**", "src/tests/a.ts", false},
		{"**/*.test.ts", "a.test.ts", true},
		{"**/*.test.ts", "src/x/a.test.ts", true},
		{"**/*.test.ts", "src/x/a.ts", false},
		{"src/**/fixtures/*.json", "src/fixtures/a.json", true},
		{"src/**/fixtures/*.json", "src/a/b/fixtures/a.json", true},
		{"src/**/fixtures/*.json", "src/a/b/fixtures/x/a.json", false},
		{"a**b", "a/x/b", true},
		{"tests/", "tests/a/b.ts", true},
		{"tests/", "tests", false},
		{"src/*.test.js", "src/a.test.js", true},
		{"src/*.test.js", "src/x/a.test.js", false},
		{"src/?.ts", "src/a.ts", true},
		{"src/?.ts", "src//.ts", false},
		{"src/[ab].ts", "src/b.ts", true},
		{"src/[^ab].ts", "src/c.ts", true},
		{"src/[^ab].ts", "src/a.ts", false},
		{"src/[]a].ts", "src/].ts", true},
		{`src/\*.ts`, "src/*.ts", true},
		{`src/\*.ts`, "src/a.ts", false},
		{`x[\[]`, "x[", true},
	}
	for _, c := range cases {
		if got := Match(c.pattern, c.path); got != c.want {
			t.Errorf("Match(%q, %q) = %v, want %v", c.pattern, c.path, got, c.want)
		}
	}
}

func TestRegularExpressionsStillMatch(t *testing.T) {
	// Protected test patterns were unanchored regular expressions.
	for _, c := range []struct{ pattern, path string }{
		{`^eval/`, "eval/check.mjs"},
		{`\.spec\.ts$`, "src/deep/a.spec.ts"},
		{`acceptance/`, "pkg/acceptance/run.sh"},
		{`^tests/(unit|e2e)/.*\.ts$`, "tests/e2e/a.ts"},
	} {
		if !Match(c.pattern, c.path) {
			t.Errorf("regular expression %q no longer matches %q", c.pattern, c.path)
		}
	}
	if Match(`^eval/`, "src/eval/x") {
		t.Error("an anchored regular expression must not widen")
	}
	// The compatibility reading is unanchored: a glob that is also a regular
	// expression matches a little wider than the glob alone.
	if !Match("tests/", "src/tests/a.ts") {
		t.Error("tests/ read as a regular expression matches anywhere")
	}
}

func TestEarlierTestPathGlobsStillMatch(t *testing.T) {
	// convergence.test-paths were path.Match globs plus "dir/" prefixes.
	paths := []string{"tests/a.js", "tests/x/a.js", "src/a.test.js", "src/x/a.test.js", "a.test.js", "lib/[x].js", "src/b.js"}
	for _, pattern := range []string{"tests/", "src/*.test.js", "*.test.js", "src/[ab].js", "lib/\\[x].js", "src/?.js", "src/[^a].js"} {
		for _, p := range paths {
			old := strings.HasSuffix(pattern, "/") && strings.HasPrefix(p, pattern)
			if ok, _ := path.Match(pattern, p); ok {
				old = true
			}
			if old && !Match(pattern, p) {
				t.Errorf("earlier glob %q matched %q and no longer does", pattern, p)
			}
		}
	}
}

func TestInvalidPatterns(t *testing.T) {
	for _, pattern := range []string{"", "  ", "[abc", "a[", `a\`, "[z-a]"} {
		if Valid(pattern) == nil {
			t.Errorf("Valid(%q) = nil, want an error", pattern)
		}
		if Match(pattern, "anything") {
			t.Errorf("invalid %q matched", pattern)
		}
	}
	// Neither form alone is required: "**/x" is no regular expression, "a(" no
	// problem as a glob.
	for _, pattern := range []string{"**/x", "a(", "tests/**"} {
		if err := Valid(pattern); err != nil {
			t.Errorf("Valid(%q) = %v", pattern, err)
		}
	}
	if !Match("a(", "a(") || Match("a(", "b") {
		t.Error("a glob-only pattern matches as a glob")
	}
}

func TestMatchAnyAndCompiled(t *testing.T) {
	if !MatchAny([]string{"[bad", "tests/**"}, "tests/a") || MatchAny([]string{"tests/**"}, "src/a") || MatchAny(nil, "a") {
		t.Fatal("MatchAny")
	}
	pt, err := Compile("**/*.go")
	if err != nil || !pt.Match("a/b.go") || pt.Match("a/b.ts") {
		t.Fatalf("compiled pattern: %v", err)
	}
	if (Pattern{}).Match("x") {
		t.Fatal("zero pattern matches nothing")
	}
}
