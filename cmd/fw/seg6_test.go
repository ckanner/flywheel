package main

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 第 6 段：答复和实际结果是一回事。没办成就说没办成，原来的暂停留着；收不完的说清剩下谁，不挡住别的。

func s6Post(j *runner, name string, m task.Message) (reply string, answered bool) {
	saveIn(task.Dir+"in/"+name+".json", m)
	j.nextRetry = 0
	j.input(task.Files("in"))
	answered = task.Read(task.Dir+"out/"+name+".json", &reply)
	return
}

// 开出了格子，可父进程一直没来报到：找回要说没确认，不能说好了；也不算启动失败。
func TestFindReportsMissingParent(t *testing.T) {
	rexFixture(t, "empty")
	defer func(ms int) { task.Config.MS.Run = ms }(task.Config.MS.Run)
	task.Save(task.Dir+"spec.json", task.Config)
	task.Config.MS.Run = 300
	start := time.Now()
	err := task.Try(func() { ctl("find", nil) })
	if err == nil || !strings.Contains(err.Error(), "run.json") {
		t.Errorf("没人报到，找回说的是 %v", err)
	}
	if took := time.Since(start); took > 4*time.Second {
		t.Errorf("报到的期限调小了，还等了 %s", took)
	}
	if _, err := os.Stat(task.Dir + "failure.json"); err == nil {
		t.Error("只是还没报到，就记成了故障")
	}
}

// 机器忙：父进程过了原来的五秒才报到，期限调长了就等得到，格子只开一个。
func TestFindWaitsForSlowParent(t *testing.T) {
	rexFixture(t, "empty")
	defer func(ms int) { task.Config.MS.Run = ms }(task.Config.MS.Run)
	task.Config.MS.Run = 20000
	var opened time.Time
	parentReports(t, func() bool {
		if _, err := os.Stat(task.Home + "/opened"); err != nil {
			return false
		}
		if opened.IsZero() {
			opened = time.Now()
		}
		return time.Since(opened) > 5500*time.Millisecond
	})
	if err := task.Try(func() { ctl("find", nil) }); err != nil {
		t.Errorf("慢了些，最后报到了，找回却说：%v", err)
	}
	if b, _ := os.ReadFile(task.Home + "/actions"); strings.Count(string(b), "\n") != 1 {
		t.Errorf("等的时候又开了格子：%q", b)
	}
}

// 继续要先办成再解除暂停。信箱被别的任务占着：继续没办成，你按的暂停留着；信箱还回来，再按一次才走。
func TestResumeRefusesOccupiedMailbox(t *testing.T) {
	j := s4Judge(t)
	s6Post(j, "p", task.Message{Op: "pause"})
	path := mailDir() + "mailbox.json"
	ours, _ := os.ReadFile(path)
	task.Save(path, "别的任务")
	j.bindMailbox()
	if j.Mailbox == "" {
		t.Fatal("没摆成要验的样子：信箱没停")
	}
	if why, ok := s6Post(j, "r1", task.Message{Op: "resume"}); !ok || why == "" || !j.Gate.Paused {
		t.Fatalf("信箱还是别人的，继续却答 %q，停着 %v", why, j.Gate.Paused)
	}
	task.Put(path, ours, 0o600)
	if why, ok := s6Post(j, "r2", task.Message{Op: "resume"}); !ok || why != "" || j.Gate.Paused || j.Mailbox != "" {
		t.Fatalf("信箱还回来了，再按继续：%q，停着 %v，信箱 %q", why, j.Gate.Paused, j.Mailbox)
	}
	s4Same(t, j)
}

// 开发、规划两格都关了，先后按了两次重开：第二个不能把第一个盖掉，先放着。
func TestSecondReopenDoesNotReplaceFirst(t *testing.T) {
	j := s4Judge(t)
	j.record("hold", facts{ID: "dev"})
	j.record("hold", facts{ID: "plan"})
	if why, ok := s6Post(j, "a", task.Message{Op: "reopen", Args: []string{"dev"}}); !ok || why != "" || j.Reopen != "dev" {
		t.Fatalf("没摆成要验的样子：%q %q", why, j.Reopen)
	}
	if why, ok := s6Post(j, "b", task.Message{Op: "reopen", Args: []string{"plan"}}); ok || j.Reopen != "dev" {
		t.Fatalf("第一个还没办，第二个答了 %q，正要重开的成了 %q", why, j.Reopen)
	}
	j.record("reopened", facts{})
	if why, ok := s6Post(j, "b", task.Message{Op: "reopen", Args: []string{"plan"}}); !ok || why != "" || j.Reopen != "plan" {
		t.Fatalf("第一个办完了，第二个：%q %v %q", why, ok, j.Reopen)
	}
}

// 停止没收干净。答复已经送出去的，一个请求只有这一个答复：原件又冒出来，也不改口、不重答。
// 答复没送出去的，重来时照这时候的事实答：停妥了答成，还没修好就答没停成、是哪个文件。
func TestStopIsAnsweredOnceAndTruthfully(t *testing.T) {
	for _, c := range []struct{ sent, fixed bool }{{true, true}, {true, false}, {false, true}, {false, false}} {
		t.Run(fmt.Sprintf("送出去了=%v，修好了=%v", c.sent, c.fixed), func(t *testing.T) {
			j := s4Judge(t)
			bad, out := task.Dir+"jobs/bad.json", task.Dir+"out/s.json"
			task.Put(bad, []byte("{"), 0o600)
			first, ok := s6Post(j, "s", task.Message{Op: "stop"})
			if !ok || !strings.Contains(first, bad) {
				t.Fatalf("没摆成要验的样子：%q", first)
			}
			sent, err := os.ReadFile(out)
			task.Must(err)
			if !c.sent {
				task.Remove(out)
			}
			if c.fixed {
				task.Remove(bad)
			}
			again := &runner{State: replay(false).State, h: j.h}
			again.record("restart", facts{})
			again.recoverGroups()
			why, ok := s6Post(again, "s", task.Message{Op: "stop"})
			if again.StopComplete != c.fixed {
				t.Fatalf("没摆成要验的样子：停妥了=%v", again.StopComplete)
			}
			if now, _ := os.ReadFile(out); c.sent && string(now) != string(sent) {
				t.Errorf("已经送出去的答复改了口：\n%s\n%s", sent, now)
			}
			if !c.sent && (!ok || (why == "") != c.fixed || !c.fixed && !strings.Contains(why, bad)) {
				t.Errorf("没送出去的，该照现在的事实答，答的是 %q", why)
			}
			if _, err := os.Stat(task.Dir + "in/s.json"); !os.IsNotExist(err) {
				t.Errorf("答过了，原件还在：%v", err)
			}
		})
	}
}

// 已经停下来了，后来又按一次停止，前面还排着坏请求和旧钩子的话：照样有答复。
func TestStoppedJudgeStillAnswersLaterStop(t *testing.T) {
	j := s4Judge(t)
	task.Put(task.Dir+"in/a.json", []byte("{"), 0o600)
	saveIn(task.Dir+"in/b.json", task.Message{Op: "stop"})
	me := proc.Self()
	saveIn(task.Dir+"in/c.json", task.Message{Op: "session", Launch: 1, PID: me.PID, HookPID: me.PID, HookBorn: me.Born})
	if why, ok := s6Post(j, "d", task.Message{Op: "stop"}); !ok || why != "" {
		t.Fatalf("后一个停止没答：%q %v", why, ok)
	}
	var why string
	if !task.Read(task.Dir+"out/b.json", &why) || why != "" {
		t.Fatalf("前一个停止：%q", why)
	}
}

// 登记的目录都列不出来（成了文件）：不等于没有登记。停止要说没停成、是哪个目录，信箱不放。
func TestUnreadableRegistrationDirectoryStillAnswers(t *testing.T) {
	for _, dir := range []string{"jobs", "seats"} {
		t.Run(dir, func(t *testing.T) {
			j := s4Judge(t)
			os.RemoveAll(task.Dir + dir)
			task.Put(task.Dir+dir, []byte("占着"), 0o600)
			why, ok := s6Post(j, "s", task.Message{Op: "stop"})
			if !ok || !strings.Contains(why, dir) {
				t.Errorf("%s 列不出来，停止答的是 %q", dir, why)
			}
			if _, err := os.Stat(mailDir() + "mailbox.json"); err != nil {
				t.Error("没收干净，信箱却放了")
			}
		})
	}
}

// state.json 前半能读、后半坏了：不能把读到一半的当现状。从流水重算，读坏的原因也要看得到。
func TestBrokenStateDoesNotLeakPartialFields(t *testing.T) {
	j := newJudge(t)
	j.record("restart", facts{})
	task.Put(task.Dir+"state.json", []byte(`{"seq": 999, "line": "半份现状", "held": 7}`), 0o600)
	got := s3State(t)
	if got["line"] == "半份现状" || got["seq"] == float64(999) || got["snapshot"] != true {
		t.Fatalf("读坏的半份混进了现状：%v", got)
	}
	if all := string(task.JSON(got)); !strings.Contains(all, "state.json") {
		t.Fatalf("没说 state.json 读坏了：%s", all)
	}
}

// 正在停和已经停了，屏幕上是两回事。
func TestStoppingIsNotStopped(t *testing.T) {
	j := s4Judge(t)
	var seen []string
	j.display = func(string) { seen = append(seen, j.Line) }
	s6Post(j, "s", task.Message{Op: "stop"})
	all := strings.Join(seen, "\n")
	if !strings.Contains(all, "正在停止") || !strings.Contains(j.Line, "已停止") || strings.Index(all, "已停止") < strings.Index(all, "正在停止") {
		t.Fatalf("停的时候写的是：%s；停完写的是 %q", all, j.Line)
	}
}
