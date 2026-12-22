package main

import (
	"fmt"
	"testing"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 原则三返工的复审（V01–V05）：会话在忙、空闲还是说不清，和一条请求是哪个会话的，各只有一处说了算。

func v5Show(j *runner) string {
	return fmt.Sprintf("会话 %s，轮 %q，钩子 %q，停着 %v，等 %+v，阶段 %q，问题 %q", j.Session, j.Turn, j.HookProblem, j.Held, j.Gate.Wait, j.Stage, j.Problem)
}

// v5Looks 裁判看几眼：收件、读记录、推进，都走正式的那一条路。
func v5Looks(j *runner, n int) {
	for range n {
		j.nextRetry = 0
		j.input(task.Files("in"))
		j.tick()
	}
}

// v5Seated 一条意见开着、信敲过了，会话 s1 坐着。
func v5Seated(t *testing.T) *runner {
	t.Helper()
	j, _ := r5Open(t)
	s10Seat(j, proc.Self())
	j.Transcript = task.Dir + "chat"
	task.Put(j.Transcript, nil, 0o600)
	t3Hook(j, task.Message{Op: "session", Session: "s1"})
	return j
}

func v5Write(j *runner, kind, id, text string) {
	r := task.Request{ID: id, Contract: j.Gate.Contract, Question: text}
	if kind == "dispute" {
		r = task.Request{ID: id, Contract: j.Gate.Contract, Issue: "x", Evidence: text}
	}
	task.Save(mailDir()+kind+".json", r)
}

// v5Stuck 改了几轮没进展，等你选接着来还是换新会话。
func v5Stuck(t *testing.T) *runner {
	t.Helper()
	j, _ := r5Open(t)
	sit := func() { j.record("launch", facts{ID: "dev", Gen: task.Generation("dev" + task.Num(j.Gate.Launch))}) }
	sit()
	for range 4 {
		launch := j.Gate.Launch
		if r5Look(j); j.Gate.Launch != launch {
			sit()
		}
		if j.Gate.Wait != nil {
			break
		}
		t3Receipt(j)
	}
	if w := j.Gate.Wait; w == nil || w.Kind != "stuck" {
		t.Fatalf("没摆成要验的样子：该等你选，%s", v5Show(j))
	}
	return j
}

var v5Bad = map[string]func(j *runner, path string){
	"没有文件（对照）": func(*runner, string) {},
	"写了一半":     func(_ *runner, path string) { task.Put(path, []byte(`{"id":"q1","contr`), 0o600) },
	"缺约定版本":    func(_ *runner, path string) { task.Put(path, []byte(`{"id":"q1","question":"?"}`), 0o600) },
	"好好的一条": func(_ *runner, path string) {
		task.Save(path, task.Request{ID: "q1", Contract: 1, Question: "旧会话的"})
	},
}

// V03：旧会话留下的文件坏了，正是你要换新会话的时候：一眼就要办成、有答复，不必先读懂旧的。
func TestFreshDoesNotReadOldFiles(t *testing.T) {
	for what, spoil := range v5Bad {
		for _, side := range []string{"fresh", "keep"} {
			t.Run(what+"/"+side, func(t *testing.T) {
				j := v5Stuck(t)
				spoil(j, mailDir()+"question.json")
				launch := j.Gate.Launch
				if why := ask(t, j, "f.json", task.Message{Op: "decide", Args: []string{task.Num(j.Gate.Wait.ID), side}}); why != "" {
					t.Fatalf("没收下：%s", why)
				}
				if side == "fresh" && j.Gate.Launch != launch+1 {
					t.Errorf("收下了，却没换会话：%s", v5Show(j))
				}
			})
		}
	}
}

// V03 的后一半：决定换会话以后，旧客户端才留下坏文件。新座位照样开得出来，不用你去删文件；新会话写自己的照办。
func TestBadOldFileDoesNotBlockNewSeat(t *testing.T) {
	for what, spoil := range v5Bad {
		t.Run(what, func(t *testing.T) {
			j := v5Stuck(t)
			t3Ask(t, j, "decide", task.Num(j.Gate.Wait.ID), "fresh")
			path := mailDir() + "question.json"
			spoil(j, path)
			v5Seat(t, j)
			if r5Look(j); j.Gate.Paused || j.Gate.Wait != nil {
				t.Fatalf("旧会话留下的又办起来了，或者挡住了：%s", v5Show(j))
			}
			task.Save(path, task.Request{ID: "q1", Contract: j.Gate.Contract, Question: "新会话自己的"})
			r5Look(j)
			if j.Gate.Wait == nil || j.Question.Question != "新会话自己的" {
				t.Errorf("新会话的问题没摆出来：%s", v5Show(j))
			}
		})
	}
}

// V04：开始缺了字段，同一轮停下时说额度用完：停下是完整的，额度照记。
func TestQuotaAfterBadStart(t *testing.T) {
	for what, bad := range map[string]string{"开始完整（对照）": "", "开始缺字段": "缺少 prompt"} {
		t.Run(what, func(t *testing.T) {
			j := t3Page(t)
			t3Hook(j, task.Message{Op: "start", Turn: "t1", InputError: bad})
			t3Hook(j, task.Message{Op: "stop", Turn: "t1", Error: "quota"})
			if !j.Gate.Quota {
				t.Errorf("额度用完没记下：%s", v5Show(j))
			}
		})
	}
}

// V05：换了启动号，新会话写了和旧会话一字不差的申诉，是新写的，要办。
func TestSameWordsFromNewSessionCount(t *testing.T) {
	j := v5Stuck(t)
	v5Write(j, "dispute", "d1", "见 a_test.go")
	t3Ask(t, j, "decide", task.Num(j.Gate.Wait.ID), "fresh")
	v5Seat(t, j)
	if r5Look(j); j.Stage != "" {
		t.Fatalf("旧会话留下的又办起来了：%s", v5Show(j))
	}
	v5Write(j, "dispute", "d1", "见 a_test.go")
	r5Look(j)
	if j.Stage != "verify" {
		t.Errorf("新会话的申诉没人理：%s", v5Show(j))
	}
}
