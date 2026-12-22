package main

import (
	"fmt"
	"os"
	"testing"
	"time"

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

// v5Grace 开场以后再调：开场会把期限都设回默认的。
func v5Grace() { task.Config.MS.Grace = 30 }

// V01：开始钩子缺轮号，对话记录却已经读到了同一轮的开始。这就是它说的那一轮，不是以前的；这一轮好好结束了，就清楚了。
func TestUnclearStartIsTheTurnInTranscript(t *testing.T) {
	const start, end = `{"type":"start","turn":"t2","prompt":""}`, `{"type":"end","turn":"t2","how":"done"}`
	unclear := task.Message{Op: "start", InputError: "缺少 turn_id 或 prompt_id"}
	for order, arrive := range map[string]func(j *runner){
		"记录先到":         func(j *runner) { t3Chat(j, start); t3Hook(j, unclear); v5Looks(j, 1); t3Chat(j, end) },
		"钩子先到（对照）":     func(j *runner) { t3Hook(j, unclear); t3Chat(j, start); v5Looks(j, 1); t3Chat(j, end) },
		"开始结束都写了才收到钩子": func(j *runner) { t3Chat(j, start); t3Chat(j, end); t3Hook(j, unclear); v5Looks(j, 1) },
	} {
		for _, stop := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/有停下的钩子=%v", order, stop), func(t *testing.T) {
				j := t3Page(t)
				v5Grace()
				arrive(j)
				if stop {
					t3Hook(j, task.Message{Op: "stop", Turn: "t2"})
				} else {
					v5Looks(j, 1)
					time.Sleep(2 * task.GraceWait())
				}
				v5Looks(j, 5)
				if j.HookProblem != "" || j.Gate.Paused || j.Session != "idle" {
					t.Errorf("这一轮好好结束了，还是说不清：%s", v5Show(j))
				}
			})
		}
	}
}

// V01 的另一种：新会话的开始缺 prompt，会话号和轮号都在，座位还记着旧会话。它完整的停下不能当成旧会话的扔掉。
func TestUnclearStartOfNewSessionEnds(t *testing.T) {
	j := t3Page(t)
	v5Grace()
	t3Hook(j, task.Message{Op: "session", Session: "s1"})
	path := task.Dir + "chat2"
	task.Put(path, []byte(`{"type":"start","turn":"7","prompt":""}`+"\n"), 0o600)
	me := proc.Self()
	post := func(m task.Message) {
		m.Session, m.Turn, m.Launch, m.SeatGen, m.Path = "s2", "7", 1, s10Gen, path
		m.PID, m.HookPID, m.HookBorn = me.PID, me.PID, me.Born
		task.Save(task.Dir+"in/"+task.Token()+".json", m)
		v5Looks(j, 1)
	}
	post(task.Message{Op: "start", InputError: "缺少 prompt"})
	post(task.Message{Op: "stop"})
	v5Looks(j, 5)
	if j.HookProblem != "" || j.Gate.Paused || j.Session != "idle" {
		t.Errorf("新会话的第 7 轮好好停下了：%s", v5Show(j))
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
	task.Save(task.Config.Tree+"/.fw/"+kind+".json", r)
}

// V02：同一格里换了会话（/clear、开新的），旧会话没办的问题、申诉和换了座位一样作废；新会话用同一个编号写自己的，照办。
func TestNewSessionInSameSeatDropsPending(t *testing.T) {
	for _, kind := range []string{"question", "dispute"} {
		t.Run(kind, func(t *testing.T) {
			j := v5Seated(t)
			t3Ask(t, j, "pause")
			v5Write(j, kind, "q1", "旧会话的")
			r5Look(j)
			t3Hook(j, task.Message{Op: "session", Session: "s2"})
			t3Ask(t, j, "resume")
			r5Look(j)
			if j.Gate.Wait != nil || j.Stage != "" {
				t.Fatalf("旧会话没办的，换了会话还是办起来了：%s", v5Show(j))
			}
			v5Write(j, kind, "q1", "新会话自己的")
			r5Look(j)
			if kind == "question" && (j.Gate.Wait == nil || j.Question.Question != "新会话自己的") {
				t.Errorf("新会话的问题没摆出来：%s", v5Show(j))
			}
			if kind == "dispute" && (j.Stage != "verify" || j.Dispute.Evidence != "新会话自己的") {
				t.Errorf("新会话的申诉没去核对：%s", v5Show(j))
			}
		})
	}
	t.Run("旧申诉正在核对", func(t *testing.T) {
		j := v5Seated(t)
		v5Write(j, "dispute", "d1", "旧会话的")
		r5Look(j)
		if j.Stage != "verify" {
			t.Fatalf("没摆成要验的样子：该在核对，%s", v5Show(j))
		}
		t3Hook(j, task.Message{Op: "session", Session: "s2"})
		r5Look(j)
		if j.Stage == "verify" {
			j.record("verify.result", facts{Code: j.view.Code, Table: j.view.Table, Result: &result{Proof: "成立"}})
		}
		r5Look(j)
		if j.Gate.Wait != nil || j.Stage != "" {
			t.Errorf("旧会话的申诉照样送去评审：%s", v5Show(j))
		}
	})
	t.Run("已经摆给你的题（对照）", func(t *testing.T) {
		j := v5Seated(t)
		v5Write(j, "question", "q1", "旧会话的")
		r5Look(j)
		wait := j.Gate.Wait
		t3Hook(j, task.Message{Op: "session", Session: "s2"})
		r5Look(j)
		if wait == nil || j.Gate.Wait == nil || j.Gate.Wait.ID != wait.ID {
			t.Errorf("规格在等你答的题，换会话不动它：%s", v5Show(j))
		}
	})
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
	"重用编号": func(j *runner, path string) {
		j.remember("question", task.Request{ID: "q1", Contract: 1, Question: "头一次", Gen: j.Seats["dev"].Gen, Session: j.Thread})
		task.Save(path, task.Request{ID: "q1", Contract: 1, Question: "第二次"})
	},
}

// V03：旧会话留下的文件坏了，正是你要换新会话的时候：一眼就要办成、有答复，不必先读懂旧的。
func TestFreshDoesNotReadOldFiles(t *testing.T) {
	for what, spoil := range v5Bad {
		for _, side := range []string{"fresh", "keep"} {
			t.Run(what+"/"+side, func(t *testing.T) {
				j := v5Stuck(t)
				spoil(j, task.Config.Tree+"/.fw/question.json")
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
			path := task.Config.Tree + "/.fw/question.json"
			spoil(j, path)
			for range 6 {
				if v5Looks(j, 1); j.Seats["dev"].Gen != "" {
					break
				}
			}
			if j.Seats["dev"].Gen == "" || j.Gate.Paused {
				t.Fatalf("新座位开不出来：代号 %q，%s", j.Seats["dev"].Gen, v5Show(j))
			}
			task.Save(path, task.Request{ID: "q1", Contract: j.Gate.Contract, Question: "新会话自己的"})
			r5Look(j)
			if j.Gate.Wait == nil || j.Question.Question != "新会话自己的" {
				t.Errorf("新会话的问题没摆出来：%s", v5Show(j))
			}
		})
	}
}

// V04：开始缺了字段，同一轮停下时说额度用完：不确定解开了，额度也要记下。
func TestQuotaAfterUnclearStart(t *testing.T) {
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

// V05：新会话写了和旧会话一字不差的申诉，是新写的，要办。
func TestSameWordsFromNewSessionCount(t *testing.T) {
	j := v5Stuck(t)
	v5Write(j, "dispute", "d1", "见 a_test.go")
	t3Ask(t, j, "decide", task.Num(j.Gate.Wait.ID), "fresh")
	r5Look(j)
	j.record("launch", facts{ID: "dev", Gen: "devN"})
	task.Must(os.RemoveAll(task.Config.Tree + "/.fw/dispute.json"))
	r5Look(j)
	v5Write(j, "dispute", "d1", "见 a_test.go")
	r5Look(j)
	if j.Stage != "verify" {
		t.Errorf("新会话的申诉没人理：%s", v5Show(j))
	}
}
