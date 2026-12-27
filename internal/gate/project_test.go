package gate

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"testing"
)

func TestProjectStepLockstep(t *testing.T) {
	b, e := exec.Command("python3", "-B", "testdata/project_proof.py", "--emit").Output()
	if e != nil {
		t.Fatal(e)
	}
	rows := bytes.Split(bytes.TrimSpace(b), []byte("\n"))
	if len(rows) != 2427 {
		t.Fatal("incomplete campaign", len(rows))
	}
	var observed = map[string]bool{}
	for i, r := range rows {
		var m MapView
		var want [2]string
		pair := []any{&m, &want}
		if e = json.Unmarshal(r, &pair); e != nil || len(pair) != 2 {
			t.Fatalf("step %d: %v", i, e)
		}
		act, key := m.Step()
		if [2]string{act, key} != want {
			t.Fatalf("step %d: %s %s vs %s", i, act, key, r)
		}
		observed[act] = true
	}
	if len(observed) != 14 {
		t.Fatal(observed)
	}
}
func TestJointRequiresObservedBaseAndFourCurrentKeys(t *testing.T) {
	j := Joint{"candidate", "map", "next", "contract"}
	yes, no := true, false
	for _, x := range []Joint{{}, {"other", "map", "next", "contract"}, {"candidate", "new", "next", "contract"}, {"candidate", "map", "other", "contract"}, {"candidate", "map", "next", "new"}} {
		if j.Valid(x) || j.Start(x, &yes, &no) {
			t.Fatal(x)
		}
	}
	for _, a := range []*bool{nil, &yes, &no} {
		for _, b := range []*bool{nil, &yes, &no} {
			if j.Start(j, a, b) != (a == &yes && b == &no) {
				t.Fatal(a, b)
			}
		}
	}
}

func TestResegmentKeepsUnfinishedWork(t *testing.T) {
	g := New(3)
	g.Segment, g.Launch = 3, 5
	g.Todo = []Item{{"start", "3"}, {"contract", "2"}, {"fix", "carry"}}
	g.Resegment(3)
	if g.Segment != 1 || g.Launch != 6 || len(g.Todo) != 3 || g.Todo[0] != (Item{"start", "1"}) || g.Todo[1].Kind != "contract" || g.Todo[2].ID != "carry" {
		t.Fatal(g)
	}
	g.Resegment(1)
	if g.Launch != 6 {
		t.Fatal(g.Launch)
	}
}
