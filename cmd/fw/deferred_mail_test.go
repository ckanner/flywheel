package main

import (
	"os"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/task"
)

func TestUnresolvedRequestDefersOnlyItsNotification(t *testing.T) {
	for _, end := range []string{"receipt", "void", "retry", "ordinary", "quota", "unrelated"} {
		t.Run(end, func(t *testing.T) {
			j := newJudge(t)
			if err := os.MkdirAll(mailDir()+"inbox", 0700); err != nil {
				t.Fatal(err)
			}
			g := j.Gate
			seen := gate.Seen{Session: "idle"}
			if g.Step(seen) != "knock" {
				t.Fatal("first knock missing")
			}
			l := g.Letter
			hook.Mail(j.State, l)
			original := j.Mail[l.ID]
			read := func() string {
				t.Helper()
				hook.Mail(j.State, l)
				if err := hook.Flush(j.State); err != nil {
					t.Fatal(err)
				}
				b, err := os.ReadFile(mailDir() + "inbox/" + task.Num(l.ID) + ".md")
				if err != nil {
					t.Fatal(err)
				}
				return string(b)
			}
			first := l.Knock
			if g.Step(gate.Seen{Lost: true}) != "knock" || l != g.Letter || l.Knock == first {
				t.Fatal("expected redelivery")
			}
			g.TurnStarted("late", l.ID, first)
			closeTurn := sessionAction{Kind: "K", Turn: "late", Excused: end != "ordinary"}
			if end == "quota" {
				closeTurn.Quota = task.Moment{Born: 1}
			}
			if end == "unrelated" {
				closeTurn.Turn = "other"
			}
			j.execActions([]sessionAction{closeTurn}, facts{}, seen)
			b := read()
			if end == "ordinary" || end == "quota" || end == "unrelated" {
				if b != original || j.DeferredMail != nil {
					t.Fatal("hid unrelated work", b)
				}
				return
			}
			if !strings.Contains(b, "不要写回执") || strings.Contains(b, "要办的") || strings.Contains(b, "done/") || j.Mail[l.ID] != original || len(g.Todo) == 0 {
				t.Fatal("pending request lost or exposed work", b)
			}
			// A later start still carries the same notification. Its receipt,
			// if already written, must remain eligible even while work is hidden.
			g.TurnStarted("next", l.ID, l.Knock)
			if read() != b {
				t.Fatal("late start exposed the contents")
			}
			g.TurnStopped("next", true, seen)
			switch end {
			case "receipt":
				seen.Receipt = func(n int) bool { return n == l.ID }
				g.Step(seen)
				if !strings.Contains(read(), "状态：已办") || len(g.Todo) != 0 {
					t.Fatal("late receipt ignored")
				}
			case "void":
				g.Pause()
				g.Step(seen)
				if !strings.Contains(read(), "状态：作废") || len(g.Todo) == 0 {
					t.Fatal("lost pending work on pause")
				}
			case "retry":
				old := l.Knock
				if g.Step(seen) != "knock" || g.Letter != l || old == l.Knock || read() != original {
					t.Fatal("a fresh knock did not restore the original letter")
				}
			}
			if j.DeferredMail != nil {
				t.Fatal("stale suppression after resolution")
			}
		})
	}
}
