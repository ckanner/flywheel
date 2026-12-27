package main

import (
	"fmt"
	"slices"

	"github.com/ckanner/flywheel/internal/task"
)

// 最后一道关的纯判断账本。只吃这一代客户端的钩子和对话记录行，不看外层推出来的忙闲。
// 只有 Stir 不随流水恢复，重起或换代时由调用方传入 task.Awake()。

func lastReset(awake int64) task.LastState {
	return task.LastState{Stir: awake}
}

func lastAskName(x *task.LastOpen) string {
	return fmt.Sprintf("%s#%s@%s:%d", x.SID, x.Turn, x.When.Boot, x.When.Born)
}

func lastHook(g *task.LastState, boots []string, op, key, sid, turn, id string, born task.Moment, path string, size int64, src string, lack bool, awake int64, known bool, knock int) {
	if g.Got[id] {
		return
	}
	if g.Got == nil {
		g.Got = map[string]bool{}
	}
	g.Got[id] = true
	g.Stir = awake
	if lack {
		// 坏钩子只算动静，不改 open/over/done；坏开始另有问人那一套。
		return
	}
	for q, x := range g.Open {
		if x.At.Before(path, size) && !x.Heard && q != key {
			prev := task.Moment{Boot: born.Boot, Born: born.Born - 1}
			if compareMoment(prev, x.When, boots) < 0 {
				x.When = prev
			}
		}
	}
	switch op {
	case "start":
		floor := laterMoment(g.End, g.Over[key], boots)
		if sid != g.SID {
			floor = laterMoment(floor, g.Moved, boots)
		}
		if compareMoment(born, floor, boots) <= 0 {
			return
		}
		if _, isDone := g.Done[key]; isDone {
			// 它起来以后才写下的一轮都结束了：这一条是那一轮（或答这一句的）迟到开始。
			for _, at := range g.Done {
				if at != nil && at.Path == path && size <= at.Offset {
					return
				}
			}
		}
		if g.Open == nil {
			g.Open = map[string]*task.LastOpen{}
		}
		x := g.Open[key]
		seen := false
		if x != nil {
			// Codex can append the exact outstanding knock before its first
			// submit callback. Two observations of that knock are one prompt.
			paired := !x.Heard && knock != 0 && x.FirstKnock == knock
			seen = x.At.Before(path, size) && !paired
		} else {
			var at *task.LinePos
			if _, isDone := g.Done[key]; isDone && path != "" {
				at = &task.LinePos{Path: path, Offset: size}
			}
			x = &task.LastOpen{SID: sid, Turn: turn, When: born, At: at}
			g.Open[key] = x
		}
		x.Again = x.Again || (x.Heard && compareMoment(x.When, born, boots) != 0) || seen
		if x.Heard {
			x.When = laterMoment(born, x.When, boots)
		} else {
			x.When = born
		}
		x.Heard = true
	case "stop":
		if g.Over == nil {
			g.Over = map[string]task.Moment{}
		}
		if g.Done == nil {
			g.Done = map[string]*task.LinePos{}
		}
		g.Over[key] = laterMoment(born, g.Over[key], boots)
		if x := g.Open[key]; x != nil && x.At != nil {
			g.Done[key] = x.At
		} else if prev, ok := g.Done[key]; ok {
			g.Done[key] = prev
		} else {
			g.Done[key] = nil
		}
		if known {
			g.End = laterMoment(g.End, born, boots)
		}
		for q, x := range g.Open {
			// 未知会话来的停下说不准是谁的，只消它自己那一轮。
			if (compareMoment(x.When, born, boots) < 0 && (q == key || known)) || (q == key && !x.Heard) {
				delete(g.Open, q)
			}
		}
	case "session":
		if src != "compact" {
			if compareMoment(born, g.Moved, boots) > 0 {
				g.Moved, g.SID = born, sid
			}
			for q, x := range g.Open {
				if x.SID != sid && compareMoment(x.When, born, boots) <= 0 {
					delete(g.Open, q)
				}
			}
		} else if !known {
			// 自动压缩只在一轮中间响；末尾写着结束的（known=true）不算。
			if g.Open == nil {
				g.Open = map[string]*task.LastOpen{}
			}
			g.Open[key] = &task.LastOpen{
				SID:   sid,
				Turn:  turn,
				When:  born,
				Heard: true,
				At:    &task.LinePos{Path: path, Offset: max(0, size-1)},
			}
		}
	}
}

func lastLine(g *task.LastState, boots []string, kind, key, sid, turn, how string, at *task.LinePos, now task.Moment, awake int64, knock int) {
	g.Stir = awake
	switch kind {
	case "start":
		if _, isDone := g.Done[key]; isDone {
			g.Done[key] = at
			return
		}
		if g.Open == nil {
			g.Open = map[string]*task.LastOpen{}
		}
		x := g.Open[key]
		if x == nil {
			x = &task.LastOpen{SID: sid, Turn: turn, When: now}
			g.Open[key] = x
		}
		if x.At == nil {
			x.FirstKnock = knock
		}
		x.At = at
	case "end":
		// 早有结束凭据的，结尾行只是拖后了：停了以后又来的那一句不能跟着勾销。
		if _, isDone := g.Done[key]; isDone {
			return
		}
		x := g.Open[key]
		if x != nil && x.Again && how != "interrupted" {
			return
		}
		if x != nil && x.Heard {
			if g.Over == nil {
				g.Over = map[string]task.Moment{}
			}
			g.Over[key] = laterMoment(x.When, g.Over[key], boots)
		}
		for q, o := range g.Open {
			if q == key || (at != nil && o.At != nil && o.At.Path == at.Path && o.At.Offset < at.Offset) {
				delete(g.Open, q)
			}
		}
		if g.Done == nil {
			g.Done = map[string]*task.LinePos{}
		}
		if x != nil {
			g.Done[key] = x.At
		} else {
			g.Done[key] = nil
		}
	}
}

func lastAsks(g *task.LastState) []string {
	if len(g.Open) == 0 {
		return nil
	}
	keys := make([]string, 0, len(g.Open))
	for k := range g.Open {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, lastAskName(g.Open[k]))
	}
	return out
}

// 人看过并按了继续：这几条不再问；以后又有新的开始是另一回事。
func lastLooked(g *task.LastState, boots []string, seen []string) {
	if len(seen) == 0 || len(g.Open) == 0 {
		return
	}
	for q, x := range g.Open {
		if !slices.Contains(seen, lastAskName(x)) {
			continue
		}
		delete(g.Open, q)
		if x.Heard {
			if g.Over == nil {
				g.Over = map[string]task.Moment{}
			}
			g.Over[q] = laterMoment(x.When, g.Over[q], boots)
		}
	}
}

// lastLacks 是全程序唯一回答最后一道关“还缺哪一样”的地方。
func lastLacks(g *task.LastState, awake, quietMS int64) string {
	if awake-g.Stir < quietMS {
		return "安静"
	}
	if len(g.Open) > 0 {
		return "结束"
	}
	return ""
}
