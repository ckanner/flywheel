package gate

import "testing"

func TestAtTopWaitsForHelp(t *testing.T) {
	for _, top := range []bool{true, false} {
		g := New(1)
		w := Seen{Session: "idle", Code: "one", NoUpgrade: top}
		g.Todo = nil
		g.Last = &Result{Key: g.key(w), Stage: "checks", Fails: []string{"stale"}, Judged: true}
		got := g.Step(w)
		if top {
			if got != "ask" || g.Wait == nil || g.Wait.Kind != "stuck" || g.Wait.Arg != "noprogress" || g.Launch != 1 {
				t.Fatalf("%s %+v", got, g)
			}
		} else if got != "upgrade" || g.Launch != 2 || !g.Upgraded {
			t.Fatalf("%s %+v", got, g)
		}
	}
}
