package proc

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/task"
	"golang.org/x/sys/unix"
)

// 第 8 段：在不在、能不能办事，问了、答了才算；登记和进程活着都不能替它答。

// s8Close 让扮裁判的那个进程慢慢收尾：s8-slow 在，就拿着锁不走，问它照样答“收尾”；
// s8-mute 也在，就拿着锁、什么也不答。
func s8Close(j *Judge) {
	j.Leaving()
	if _, err := os.Stat(task.Dir + "s8-mute"); err == nil {
		time.Sleep(time.Minute) // 不走、也不答。测试自己收掉它
	}
	for _, err := os.Stat(task.Dir + "s8-slow"); err == nil; _, err = os.Stat(task.Dir + "s8-slow") {
		time.Sleep(10 * time.Millisecond)
	}
}

func s8Home(t *testing.T) (RunRecord, Judge) {
	t.Helper()
	t.Setenv("FW_HOME", t.TempDir())
	task.Init("ctl", "T1")
	task.Mk(task.Dir + "in/probe")
	task.Mk(task.Dir + "out")
	r := RunRecord{Record: Self(), Gen: "p1", JudgeGen: "j1", Since: task.Now()}
	j := Judge{Record: Self(), Parent: Self(), Gen: "j1", RunGen: "p1", Phase: "收件", Since: task.Now()}
	task.Save(task.Dir+"run.json", r)
	task.Save(task.Dir+"judge.json", j)
	return r, j
}

// 登记对、人活着，还不够：没人答话不算；只有旁听的在答、主循环没接，也只算在场，不算能办事。
func TestProbeNeedsFreshAnswer(t *testing.T) {
	r, j := s8Home(t)
	if a := r.Ask(); a.Ready || a.JudgeGen != "" {
		t.Errorf("没有人答话，却算 %+v", a)
	}
	stop := j.Listen()
	a := r.Ask()
	stop()
	if a.Ready || a.JudgeGen != "j1" || a.Phase == "" {
		t.Errorf("主循环没接，该是“在场、还不能办事、说得出在哪一步”，实际 %+v", a)
	}
	stop = j.Listen()
	defer stop()
	done := make(chan struct{})
	go func() { defer close(done); j.Answer(Answer{Ready: true}, 5*time.Second) }()
	if a := r.Ask(); !a.Ready {
		t.Errorf("主循环接了，还是没算就绪：%+v", a)
	}
	<-done
	if left, _ := os.ReadDir(task.Dir + "in/probe"); len(left) != 0 {
		t.Errorf("问完留下了 %d 份询问", len(left))
	}
}

// 问出去以后换了一代：旧的那一代答的“就绪”不能算在新的头上。
func TestProbeRejectsReplacedJudge(t *testing.T) {
	r, _ := s8Home(t)
	got := make(chan Answer)
	go func() { got <- r.Ask() }()
	var asked []string
	waitFor(t, func() bool { asked, _ = task.List("in/probe"); return len(asked) == 1 })
	now := r
	now.JudgeGen = "j2"
	task.Save(task.Dir+"run.json", now)
	task.Reply(asked[0], Answer{JudgeGen: "j1", Ready: true})
	if a := <-got; a.Ready {
		t.Errorf("旧的一代答的，算成了现在就绪：%+v", a)
	}
}

// 连着问，也从不去碰 run.lock：真要接手的那一个随时拿得到。
func TestProbeDoesNotTakeRunLock(t *testing.T) {
	r, j := s8Home(t)
	defer j.Listen()()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 6 {
			r.Ask()
		}
	}()
	for {
		select {
		case <-done:
			if _, err := os.Stat(task.Dir + "run.lock"); err == nil {
				t.Error("只是问一问，却建了 run.lock")
			}
			return
		default:
			time.Sleep(time.Millisecond)
		}
	}
}

// 前一份收尾要很久：它还答得出“在收尾”，新来的就一直等，过了几个期限也不走，等它放手就接上；
// 它拿着锁却不答话了，才按期限走。
func TestHandoverRenewsWhileClosing(t *testing.T) {
	for _, mute := range []bool{false, true} {
		t.Setenv("FW_HOME", t.TempDir())
		t.Setenv("FW_PROC_TEST", "yes")
		t.Setenv("FW_HOST", "none")
		t.Setenv("REX_BLOCK", "same")
		task.Init("run", "T1")
		task.Mk(task.Dir)
		spec := task.Spec{}
		spec.MS.Run = 2000 // 带竞态检测时进程退得慢，期限太短会把“正在退”当成“不答话”
		task.Save(task.Dir+"spec.json", spec)
		task.Put(task.Dir+"s8-slow", nil, 0o600)
		if mute {
			task.Put(task.Dir+"s8-mute", nil, 0o600)
		}
		start := func() (*exec.Cmd, chan struct{}) {
			c := exec.Command(task.Self, "run", "T1")
			task.Must(c.Start())
			gone := make(chan struct{})
			go func() { c.Wait(); close(gone) }()
			// 断言没过也要收：新来的没按期限走，就一直挂着、拿着已经删掉的目录里的锁（交回前查到三个，活了十几个小时）
			t.Cleanup(func() {
				select {
				case <-gone:
				default:
					c.Process.Kill()
					<-gone
				}
			})
			return c, gone
		}
		old, oldGone := start()
		var judge Record
		waitFor(t, func() bool {
			return task.Read(task.Dir+"child", &judge) && judge.Alive() && Registration().Ask().Ready
		})
		task.Must(unix.Kill(old.Process.Pid, unix.SIGKILL))
		<-oldGone
		next, nextGone := start()
		select {
		case <-nextGone:
			if !mute {
				t.Error("前一份还在收尾、也答得出来，新来的等不及先走了")
			}
		case <-time.After(8 * time.Second): // 四个期限
			if mute {
				t.Error("前一份不答话了，新来的还一直等")
			}
		}
		if !judge.Alive() {
			t.Fatal("没摆成要验的样子：前一份的裁判早就走了")
		}
		if mute {
			judge.Kill(false, soon())
		} else {
			task.Remove(task.Dir + "s8-slow")
			waitFor(t, func() bool { r := Registration(); return r.PID == next.Process.Pid && r.Ask().Ready })
			task.Put(task.Dir+"quit", nil, 0o600)
			<-nextGone
		}
		waitFor(t, func() bool { return !judge.Alive() && lockFree() })
	}
}

// 等裁判就绪的时候，父的眼看着没了：不是“还在起”，马上说；给了接手的办法，就接手、等新的那一代，不白等满期限。
func TestReadyNoticesParentGone(t *testing.T) {
	for _, takeOver := range []bool{false, true} {
		t.Setenv("FW_HOME", t.TempDir())
		task.Init("ctl", "T1")
		task.Mk(task.Dir + "in/probe")
		c := exec.Command("sleep", "0.3")
		task.Must(c.Start())
		parent := Lookup(c.Process.Pid)
		go c.Wait()
		task.Save(task.Dir+"run.json", RunRecord{Record: parent, Gen: "p1", JudgeGen: "j1", Since: task.Now()})
		var stop func()
		var restart func()
		calls := 0
		if takeOver {
			restart = func() {
				calls++
				j := Judge{Record: Self(), Parent: Self(), Gen: "j2", RunGen: "p2", Phase: "收件", Since: task.Now()}
				stop = j.Listen()
				task.Save(task.Dir+"judge.json", j)
				task.Save(task.Dir+"run.json", RunRecord{Record: Self(), Gen: "p2", JudgeGen: "j2", Since: task.Now()})
				go j.Answer(Answer{Ready: true}, 5*time.Second)
			}
		}
		at := time.Now()
		var a Answer
		err := task.Try(func() { a = WaitReady(restart) })
		if took := time.Since(at); took > 4*time.Second {
			t.Errorf("接手=%v：父的没了，还等了 %v", takeOver, took)
		}
		if takeOver && (err != nil || !a.Ready || a.JudgeGen != "j2" || calls != 1) {
			t.Errorf("该接手一次、等到新的那一代：%v %+v，接了 %d 次", err, a, calls)
		}
		if !takeOver && (err == nil || !strings.Contains(err.Error(), "父进程已退出")) {
			t.Errorf("没人接手，该马上说父的没了：%v", err)
		}
		if stop != nil {
			stop()
		}
	}
}

// N01：等就绪的时候父的一次次正常退了（任务已经停了，起来的裁判一看就走）：一次等待最多接手一次，不能一圈圈地拉。
func TestReadyTakesOverAtMostOnce(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	task.Init("ctl", "T1")
	task.Mk(task.Dir + "in/probe")
	start := func() {
		c := exec.Command("sleep", "0.2")
		task.Must(c.Start())
		go c.Wait()
		task.Save(task.Dir+"run.json", RunRecord{Record: Lookup(c.Process.Pid), Gen: task.Generation(task.Token()), Since: task.Now()})
	}
	start()
	calls := 0
	at := time.Now()
	task.Try(func() { WaitReady(func() { calls++; start() }) })
	if calls > 1 {
		t.Errorf("父的每次都正常退了，一次等待里接手了 %d 次", calls)
	}
	if took := time.Since(at); took > 5*time.Second {
		t.Errorf("父的早就不在了，还等了 %v", took)
	}
}

// N01：父的留下了“正常退了”的结论（任务已停止，或者正常退场），等就绪的人不接手，当场说原因。
func TestReadyDoesNotRestartNormalExit(t *testing.T) {
	for _, why := range []string{Stopped, "父进程已正常退出"} {
		t.Setenv("FW_HOME", t.TempDir())
		task.Init("ctl", "T1")
		task.Mk(task.Dir + "in/probe")
		task.Save(task.Dir+"run.json", RunRecord{Record: Record{PID: os.Getpid(), Born: 1}, Gen: "p1", JudgeGen: "j1", Since: task.Now(), Exit: why})
		calls := 0
		at := time.Now()
		err := task.Try(func() { WaitReady(func() { calls++ }) })
		if calls != 0 || err == nil || !strings.Contains(err.Error(), why) || time.Since(at) > time.Second {
			t.Errorf("%s：接手了 %d 次，%v 后说的是 %v", why, calls, time.Since(at), err)
		}
	}
}

// N04 机器忙，正在收尾的旧裁判答得慢了几百毫秒：ms.run 给得长，问的人也要等得长，不能当成没答话。
func TestSlowAnswerStillCounts(t *testing.T) {
	r, _ := s8Home(t)
	task.Config.MS.Run = 6000
	go func() {
		for {
			if asked, _ := task.List("in/probe"); len(asked) > 0 {
				time.Sleep(400 * time.Millisecond)
				task.Reply(asked[0], Answer{JudgeGen: "j1", Phase: Closing})
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	if a := r.Ask(); a.JudgeGen != "j1" || a.Phase != Closing {
		t.Errorf("答话晚了 400 毫秒（ms.run 是 6 秒），就当成没答：%+v", a)
	}
}
