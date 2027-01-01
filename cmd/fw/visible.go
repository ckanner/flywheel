package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/task"
)

// 现状是显示用的快照。裁判从不拿它续跑，重放和幂等判断需要的历史只留在流水和内存里。
func visibleState(s *task.State) *task.State {
	v := *s
	v.Decisions, v.UsedFiles, v.Progressed, v.Retries = nil, nil, nil, nil
	v.Turns, v.Closed, v.Halts, v.Handled = nil, nil, nil, nil
	v.TurnHeard, v.TurnMore, v.Boots = nil, nil, nil
	v.LastGate.Over, v.LastGate.Done, v.LastGate.Got = nil, nil, nil
	v.Paths, v.Chats = nil, nil
	if p := s.Transcript; p != "" {
		if c, ok := s.Chats[p]; ok {
			v.Chats = map[string]task.Cursor{p: c}
		}
	}
	v.Rulings = nil
	for _, r := range s.Rulings {
		if r.Letter == 0 && !r.Withdrawn {
			v.Rulings = append(v.Rulings, r)
		}
	}
	v.Mail = nil
	v.Texts = map[string]string{}
	add := func(kind, id string) {
		name := kind + " " + id
		if text, ok := s.Texts[name]; ok {
			v.Texts[name] = text
		}
	}
	items := func(group []gate.Item) {
		for _, item := range group {
			if item.Kind == "fix" || item.Kind == "ruled" {
				if id, _, check := strings.Cut(item.ID, "\x00"); check {
					add("check", id)
				} else {
					add("review", id)
				}
			} else {
				add(item.Kind, item.ID)
			}
		}
	}
	g := s.Gate
	if g == nil || v.StopComplete {
		return &v
	}
	items(g.Todo)
	if l := g.Letter; l != nil && l.State != "void" && l.State != "done" {
		items(l.Items)
		if text := s.Mail[l.ID]; text != "" {
			v.Mail = map[int]string{l.ID: text}
		}
	}
	for _, id := range g.Open {
		add("review", id)
	}
	if r := g.Last; r != nil {
		for _, id := range r.Open {
			add("review", id)
		}
		for _, id := range r.Fails {
			name, _, _ := strings.Cut(id, "\x00")
			add("check", name)
		}
	}
	if a := g.Wait; a != nil {
		switch a.Kind {
		case "deliver":
			for id, key := range g.Rework {
				if key == nil || a.Key == nil || *key != *a.Key {
					add("rework", id)
				}
			}
		case "appeal", "dispute":
			add("review", a.Arg)
		}
	}
	return &v
}

type oversizeNotice struct {
	Seq    int
	Reason string
}

func (j *runner) writeState() {
	j.logNote, j.oversize = "", ""
	v := visibleState(j.State)
	if st, err := task.Stat(task.Dir + "events.jsonl"); err == nil {
		v.EventsBytes = st.Size()
		if v.EventsBytes >= 256<<20 {
			j.logNote = fmt.Sprintf("流水 events.jsonl 已有 %d 字节，继续保留全部记录", v.EventsBytes)
		}
	} else if !os.IsNotExist(err) {
		j.logNote = err.Error()
	}
	j.Warning = j.warnings()
	data := task.JSON(published{v, j.Warning})
	if len(data) > task.JSONLimit {
		var fields map[string]json.RawMessage
		task.Must(json.Unmarshal(data, &fields))
		var field string
		for name, value := range fields {
			if len(value) > len(fields[field]) {
				field = name
			}
		}
		// 不覆盖上一份，也不靠崩溃传递诊断。继续收停止请求，拒绝来自旧页的答复。
		j.oversize = fmt.Sprintf("state.json 超过 16 MiB，最大项 %s 有 %d 字节，已保留上一份", field, len(fields[field]))
		j.logNote = strings.TrimSpace(j.logNote + "\n" + j.oversize)
		j.Warning = j.warnings()
		task.Save(task.Dir+"oversize.json", oversizeNotice{j.Seq, j.oversize})
		return
	}
	task.Put(task.Dir+"state.json", data, 0600)
	if _, err := task.Lstat(task.Dir + "oversize.json"); err == nil {
		task.Remove(task.Dir + "oversize.json")
	}
}
