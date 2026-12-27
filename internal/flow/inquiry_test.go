package flow

import (
	"github.com/ckanner/flywheel/internal/project"
	"github.com/ckanner/flywheel/internal/task"
	"strings"
	"testing"
)

func TestStandaloneReadEvidence(t *testing.T) {
	c := project.Material{Files: map[string][]byte{"a": []byte("line one\nline two\n")}}
	if reviewWitness(c, nil) {
		t.Fatal("empty findings cannot imply a read")
	}
	x := task.Citation{Path: "a", Start: 1, End: 2, Quote: "line one\nline two"}
	if !reviewWitness(c, []task.Citation{x}) {
		t.Fatal("good evidence")
	}
	x.Start = 2
	if reviewWitness(c, []task.Citation{x}) {
		t.Fatal("wrong range")
	}
	good := task.Finding{Path: "a", Severity: "P1", Start: 1, End: 1, Quote: "line one", Trigger: "open sample", Impact: "crash", Fix: "guard empty list"}
	empty, lie, minor := good, good, good
	empty.Impact = empty.Trigger
	lie.Quote = "injected"
	minor.Severity = "P3"
	r := Grade(task.Inquiry{}, c, Findings{Rows: []task.Finding{empty, minor, lie, good}})
	if r.Rows[0].Severity != "P1" || r.Rows[1].Severity != "P3" || r.Rows[2].Advisory == "" || r.Rows[3].Advisory == "" || !strings.Contains(r.Title, "2 条已核引文") || r.Limit != WeakReview {
		t.Fatal(r)
	}
}
func TestNoAuthorReview(t *testing.T) {
	x := task.Client{Door: "codex", Command: []string{"codex"}, Native: true}
	q := &task.Inquiry{Kind: "review", Author: "codex", Reviewer: x, Commit: strings.Repeat("a", 40), Request: "x"}
	s := task.Spec{Inquiry: q, Tree: "/h/work/T/inspect", Main: "/r", Dev: x, Segments: 1, Base: q.Commit}
	if ValidateInquiry("/h", "T", s) == nil {
		t.Fatal("author reviewed own work")
	}
	q.Author = "claude"
	if e := ValidateInquiry("/h", "T", s); e != nil {
		t.Fatal(e)
	}
	s.Order = "order"
	if ValidateInquiry("/h", "T", s) == nil {
		t.Fatal("build attached")
	}
}
