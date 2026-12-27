package main

import (
	"encoding/json"
	"testing"

	"github.com/ckanner/flywheel/internal/task"
)

func TestFirstKnockAndLateHook(t *testing.T) {
	for _, x := range []struct {
		label        string
		line, submit int
		again        bool
		hold         bool
	}{
		{"same", 5, 5, false, false}, {"different", 5, 9, false, true}, {"plain", 0, 0, false, true},
		{"interruption", 5, 0, false, true}, {"twice", 5, 5, true, true},
	} {
		t.Run(x.label, func(t *testing.T) {
			g := lastReset(1)
			at := task.Moment{Boot: "b", Born: 1}
			lastLine(&g, nil, "start", "k", "thread", "turn", "", &task.LinePos{Path: "log", Offset: 37}, at, 1, x.line)
			var restored task.LastState
			if e := json.Unmarshal(task.JSON(g), &restored); e != nil {
				t.Fatal(e)
			}
			g = restored
			lastHook(&g, nil, "start", "k", "thread", "turn", "h1", at, "log", 84, "", false, 2, true, x.submit)
			if x.again {
				at.Born++
				lastHook(&g, nil, "start", "k", "thread", "turn", "h2", at, "log", 84, "", false, 3, true, x.submit)
			}
			at.Born++
			lastLine(&g, nil, "end", "k", "thread", "turn", "done", &task.LinePos{Path: "log", Offset: 85}, at, 4, 0)
			if lastLacks(&g, 5003, 5000) != "安静" || (lastLacks(&g, 5004, 5000) == "结束") != x.hold {
				t.Fatal(x, g)
			}
		})
	}
}
