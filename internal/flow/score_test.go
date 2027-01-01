package flow

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/task"
)

func TestApprovedScoreProjectionAndCandidate(t *testing.T) {
	o, j := fixture(t)
	data := []byte(`{"cases":[{"id":"C1","input":"-1","expect":"1","private":false,"required":false},{"id":"C2","input":"99","expect":"99","private":true,"required":true}]}`)
	g, e := ImportSet(j.Home, data)
	check(t, e)
	other, e := ImportSet(j.Home, data)
	if e != nil || other.ID != g.ID {
		t.Fatal("non-idempotent import", e)
	}
	command := `v=$(/bin/cat); if [ "$v" -lt 1 ] && /usr/bin/grep -q 'max' clamp.py; then printf 1; else printf %s "$v"; fi`
	config := `[check.values]
run='''` + command + `'''
[check.values.metric]
samples=2
threshold=2.0
relation=">="
suite="` + g.ID + `"`
	o.Project, e = agreement.ProjectFile([]byte(config))
	check(t, e)
	o.Raw = strings.Replace(o.Raw, "现在不过] "+testCmd, "量数值] "+command, 1)
	page, e := agreement.Parse(o.Raw)
	check(t, e)
	proposal, e := measure(t.Context(), j.Home, j.User, o, page, o.Root)
	check(t, e)
	o = proposal.Order
	_, e = o.Page()
	check(t, e)
	check(t, o.attach(j.Home))
	check(t, o.attach(j.Home))
	path := o.Tree + "/.fw/agreement/metrics-1.json"
	note, e := os.ReadFile(path)
	check(t, e)
	if bytes.Contains(note, []byte(`"99"`)) || !bytes.Contains(note, []byte(`"C1"`)) || !bytes.Contains(note, []byte(`"C2"`)) || !bytes.Contains(note, []byte(g.ID)) {
		t.Fatal("wrong visible projection", string(note))
	}
	if got := o.Before.Observed["A1"]; got.Mean != 1 || got.Spread != 0 || !got.Complete(2) {
		t.Fatal(got)
	}
	_, e = Seal(j.Home, o)
	check(t, e)
	j.Spec, e = o.Spec()
	check(t, e)
	j.Order = j.Spec.Order
	put(t, o.Tree, ".fw/task.md", o.Raw)
	put(t, o.Tree, "clamp.py", "def limit(n): return max(n, 1)\n")
	loadCandidate(t, &j, 1, "check")
	ref := `{"A1.1":"suite#C1"}`
	j.Key[3] = agreement.Digest(ref)
	put(t, j.Source, ".fw/cases.json", ref)
	r := do(t, j)
	if r.Checks == nil || len(r.Failures()) != 0 || r.Checks.Items["A1"].Mean != 2 || bytes.Contains(task.JSON(r), []byte(`"99"`)) {
		t.Fatal(r.Checks, r.Failures())
	}
	m := o.Before.Observed["A1"]
	m.Spread++
	o.Before.Observed["A1"] = m
	if _, e = o.Page(); e == nil {
		t.Fatal("invalid baseline accepted")
	}
	m.Spread--
	o.Before.Observed["A1"] = m
	check(t, os.Remove(j.Home+"/samples/"+g.ID+".json"))
	if e = o.attach(j.Home); e == nil {
		t.Fatal("missing originals")
	}
}
