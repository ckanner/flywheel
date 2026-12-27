package agreement

import "testing"

func TestProjectFilePolicySurvivesFactsTable(t *testing.T) {
	const data = `[git]
from = "main"
into = "release"
[check.all]
run = "make test"
report = "junit.xml"
[paths]
tests = ["**/*_test.go"]
risky = ["infra/**"]
[app]
start = "make run"
ready = "http://127.0.0.1:$PORT"
[facts]
stats = "service report"
never = ["push", "apply"]
`
	p, e := ProjectFile([]byte(data))
	if e != nil || p.Git.Into != "release" || p.Check["all"].Report != "junit.xml" || len(p.Never) != 2 || !p.Test("src/deep/stuff_test.go") || !Matches(p.Paths.Risky, "project.toml") || p.App.Start == "" || p.Facts["stats"] != "service report" {
		t.Fatal(p, e)
	}
	for _, s := range []string{"never = ['export']\n" + data, data + "bogus = [1]", "[paths]\ntestsz = ['*']", "[check.lint]\nrun = ''", "[facts]\nnever = 5", "[facts]\nnever=[' ']", "never=[1]"} {
		if _, e := ProjectFile([]byte(s)); e == nil {
			t.Fatal(s)
		}
	}
}
