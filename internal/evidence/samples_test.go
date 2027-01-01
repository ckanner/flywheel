package evidence

import (
	"bytes"
	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/task"
	"os"
	"strings"
	"testing"
)

func testSet() Set {
	return Set{Cases: []Sample{
		{"C1", "one\n", "one\n", false, false},
		{"C2", "withheld prompt\n", "withheld answer\n", true, true},
		{"C3", "three\n", "three\n", false, false},
	}}
}
func TestSetRefusesAmbiguousExamples(t *testing.T) {
	valid := task.JSON(testSet())
	set, e := ParseSet(valid)
	if e != nil || len(set.Public().Cases) != 2 || len(set.Grade().Required) != 1 || bytes.Contains(task.JSON(set.Public()), []byte("withheld")) {
		t.Fatal(set, e)
	}
	for _, s := range []string{
		strings.ReplaceAll(string(valid), `"private":true`, `"private":false`),
		strings.ReplaceAll(string(valid), "C2", "C1"),
		strings.ReplaceAll(string(valid), "C1", "C1#C2"),
		strings.ReplaceAll(string(valid), "withheld prompt", "one"),
		strings.ReplaceAll(string(valid), `"expect":`, `"expect":null,"Expect":`),
		strings.ReplaceAll(string(valid), `"expect":`, `"unknown":`),
		strings.ReplaceAll(string(valid), `"required":true`, `"required":null`),
	} {
		if _, e := ParseSet([]byte(s)); e == nil || strings.Contains(e.Error(), "withheld") {
			t.Fatal(s, e)
		}
	}
}
func TestPrivateScoreRequiresEveryRedLine(t *testing.T) {
	s := demo(t)
	set := testSet()
	g := set.Grade()
	d, e := SampleDir(s.Lab.Home, true)
	if e != nil {
		t.Fatal(e)
	}
	write(t, d, g.ID+".json", string(task.JSON(set)))
	command := "test ! -r '" + d + "/" + g.ID + ".json' && test ! -e prev && touch prev && /bin/sh score"
	s.Page.Criteria[0].Text = command
	s.Page.Criteria[0].Expect = agreement.Metric
	s.Project.Check = map[string]agreement.Command{"grade": {Run: command, Metric: &agreement.Target{Relation: ">=", Threshold: 2, Samples: 2, Suite: g.ID}}}
	s.Cases = map[string]string{"A1.1": "suite#C1"}
	write(t, s.Original, "score", "cat\n")
	write(t, s.Source, "score", "cat\n")
	b, e := s.Baseline(t.Context(), "base")
	m := b.Observed["A1"]
	if e != nil || !m.Complete(2) || m.Mean != 2 || len(m.Missed) != 1 || m.Missed[0] != "C2" || bytes.Contains(task.JSON(b), []byte("withheld")) {
		t.Fatal(e, m)
	}
	s.Before = b
	c, e := s.Check(t.Context())
	if e != nil || len(c.Fails) != 1 || c.Fails[0].ID != "A1#C2" || bytes.Contains(task.JSON(c), []byte("withheld")) {
		t.Fatal(c, e)
	}
	write(t, s.Source, "score", "read -r v;case $v in three) echo other;; one) echo one;; *) echo \"$v\" | sed s/prompt/answer/;; esac\n")
	c, e = s.Check(t.Context())
	if e != nil || len(c.Fails) != 0 || c.Items["A1"].Mean != 2 || c.Cases["A1.1"].Name != "C1" {
		t.Fatal(c, e)
	}
	s.Cases["A1.1"] = "suite#C2"
	c, e = s.Check(t.Context())
	if e != nil || len(c.Fails) != 1 || c.Fails[0].ID != "A1.1" {
		t.Fatal(c, e)
	}
	write(t, s.Source, "score", "cat >&2;exit 3\n")
	c, e = s.Check(t.Context())
	if e != nil || len(c.Fails) == 0 || bytes.Contains(task.JSON(c), []byte("withheld")) {
		t.Fatal(c, e)
	}
	if e = os.WriteFile(d+"/"+g.ID+".json", []byte("withheld substitute"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Check(t.Context()); e == nil || strings.Contains(e.Error(), "withheld") {
		t.Fatal("replaced suite", e)
	}
}
