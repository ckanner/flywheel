package proc

import (
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/task"
)

// 第 3 段：父进程监管子裁判。这里的子裁判是测试自己（见 TestMain 的 judge），
// 每次起来都在 s3-starts 记一行；s3-fail 在就马上失败，s3-fail-once 只失败一次，
// 其余时候接过收件、报“恢复”，然后等着，直到父进程没了或者有 quit。
func s3Judge() bool {
	if f, err := os.OpenFile(task.Dir+"s3-starts", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		f.WriteString("x\n")
		f.Close()
	}
	if _, err := os.Stat(task.Dir + "s3-fail"); err == nil {
		os.Exit(1)
	}
	if err := os.Remove(task.Dir + "s3-fail-once"); err == nil {
		os.Exit(1)
	}
	if _, err := os.Stat(task.Dir + "s3-take"); err != nil {
		return false
	}
	j := Judge{Record: Self(), Attempt: os.Args[4]}
	lock := j.TakeInbox()
	if lock == nil {
		return true
	}
	defer lock.Close()
	Recovered()
	task.Save(task.Dir+"child", Self())
	parent, _ := strconv.Atoi(os.Args[3]) // 按起它的那个父进程认，不按现在的：父的可能已经先走了
	for os.Getppid() == parent {
		time.Sleep(10 * time.Millisecond)
		if _, err := os.Stat(task.Dir + "quit"); err == nil {
			break
		}
	}
	return true
}

func s3Starts() int {
	b, _ := os.ReadFile(task.Dir + "s3-starts")
	return strings.Count(string(b), "\n")
}

func s3Failure(t *testing.T) Failure {
	t.Helper()
	var f Failure
	task.Read(task.Dir+"failure.json", &f)
	return f
}

// s3Run 起一个父进程（fw run 的替身），测试结束时按号和出生时间收掉它和它的子裁判。
func s3Run(t *testing.T) Record {
	t.Helper()
	c := exec.Command(task.Self, "run", "T1")
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	task.Must(c.Start())
	go c.Wait()
	var parent Record
	waitFor(t, func() bool { parent = Lookup(c.Process.Pid); return parent.Alive() })
	t.Cleanup(func() {
		// 先收父进程、等它真没了，再看它最后起的是哪个子裁判：不然收的当口它又起一个，就漏了
		if parent.Alive() {
			parent.Kill(false, soon())
		}
		for end := time.Now().Add(3 * time.Second); parent.Alive() && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		}
		var child Record
		if task.Read(task.Dir+"child", &child) && child.Born != 0 && child.Alive() {
			child.Kill(false, soon())
		}
	})
	return parent
}

func s3Home(t *testing.T, files ...string) {
	t.Helper()
	t.Setenv("FW_HOME", t.TempDir())
	t.Setenv("FW_PROC_TEST", "yes")
	task.Init("run", "T1")
	task.Mk(task.Dir)
	task.Mk(task.Dir + "in")
	task.Mk(task.Dir + "out")
	for _, f := range files {
		task.Put(task.Dir+f, nil, 0o600)
	}
}

// s3Held 等到连续失败三次、停了重启。
func s3Held(t *testing.T) Failure {
	t.Helper()
	waitFor(t, func() bool { return s3Failure(t).Held })
	return s3Failure(t)
}

// 同一阶段连着失败三次就停下，不再自己起；之后再等一阵也不起。
func TestSupervisorStopsAfterThreeFailures(t *testing.T) {
	s3Home(t, "s3-fail")
	s3Run(t)
	f := s3Held(t)
	if f.Count != 3 || f.Role != "judge" || f.Reason == "" {
		t.Fatalf("停下时的记录不对：%+v", f)
	}
	time.Sleep(3500 * time.Millisecond)
	if n := s3Starts(); n != 3 {
		t.Fatalf("连着失败三次就该停，实际起了 %d 次", n)
	}
}

// 停下以后修好了、明确按继续：再起一次，起来以后记下恢复的时间。
func TestSupervisorRestartsAfterExplicitResume(t *testing.T) {
	s3Home(t, "s3-fail")
	s3Run(t)
	s3Held(t)
	os.Remove(task.Dir + "s3-fail")
	task.Put(task.Dir+"s3-take", nil, 0o600)
	task.Save(task.Dir+"in/r.json", task.Message{Op: "resume"})
	waitFor(t, func() bool { return s3Starts() == 4 })
	waitFor(t, func() bool { f := s3Failure(t); return !f.Held && f.Recovered != 0 })
	if _, err := os.Stat(task.Dir + "in/r.json"); err != nil {
		t.Fatal("继续请求该留给起来的裁判去办，父进程不该替它收掉")
	}
}

// 停下以后父进程也换了一个：新的照样从故障记录接着停，不因为换了父进程又白得三次机会。
func TestSupervisorKeepsFailureAcrossRestart(t *testing.T) {
	s3Home(t, "s3-fail")
	parent := s3Run(t)
	s3Held(t)
	parent.Kill(false, soon())
	waitFor(t, func() bool { return !parent.Alive() })
	s3Run(t)
	time.Sleep(2 * time.Second)
	if n := s3Starts(); n != 3 {
		t.Fatalf("换了父进程，又起了裁判：一共 %d 次", n)
	}
}

// 子裁判退了、父进程正在等着重起：这时按停止，退避里就要答复，答复里说清是什么故障。
func TestSupervisorAnswersDuringBackoff(t *testing.T) {
	s3Home(t, "s3-fail-once")
	s3Run(t)
	waitFor(t, func() bool { return s3Failure(t).Count == 1 })
	task.Save(task.Dir+"in/s.json", task.Message{Op: "stop"})
	start := time.Now()
	var why string
	waitFor(t, func() bool { return task.Read(task.Dir+"out/s.json", &why) })
	if took := time.Since(start); took > 900*time.Millisecond || !strings.Contains(why, "judge") {
		t.Fatalf("退避期间按停止，%s 才答复：%q", took, why)
	}
}

// 答复已经写了、原件还没删就断了：父进程只补删原件，不改答复，也不因为它去重起。
func TestSupervisorPreservesExistingReply(t *testing.T) {
	s3Home(t)
	task.Save(task.Dir+"failure.json", Failure{Role: "judge", Phase: "运行裁判", Reason: "旧", Count: 3, Held: true, At: task.Now()})
	task.Save(task.Dir+"out/x.json", "原来的答复")
	task.Save(task.Dir+"in/x.json", task.Message{Op: "stop"})
	s3Run(t)
	waitFor(t, func() bool { _, err := os.Stat(task.Dir + "in/x.json"); return os.IsNotExist(err) })
	time.Sleep(500 * time.Millisecond)
	var why string
	if !task.Read(task.Dir+"out/x.json", &why) || why != "原来的答复" || s3Starts() != 0 {
		t.Fatalf("已经答过的请求又办了一次：答复 %q，起了 %d 次裁判", why, s3Starts())
	}
}

// 钩子发来的停止（带启动号）不是你按的停止：父进程不替它答，也不因为它重起。
func TestSupervisorIgnoresHookStop(t *testing.T) {
	s3Home(t)
	task.Save(task.Dir+"failure.json", Failure{Role: "judge", Phase: "运行裁判", Reason: "旧", Count: 3, Held: true, At: task.Now()})
	task.Save(task.Dir+"in/h.json", task.Message{Op: "stop", Launch: 1})
	s3Run(t)
	time.Sleep(time.Second)
	if _, err := os.Stat(task.Dir + "out/h.json"); err == nil || s3Starts() != 0 {
		t.Fatalf("把钩子的停止当成了你按的：答复在 %v，起了 %d 次裁判", err == nil, s3Starts())
	}
}

// 上一代裁判留下的登记写着旧的阶段和原因；这一代换了个原因退出，不能把旧的套给它。
func TestSupervisorIgnoresPreviousJudgeFailure(t *testing.T) {
	s3Home(t, "s3-fail-once")
	task.Save(task.Dir+"judge.json", Judge{Record: Record{PID: 1, Born: 1}, Attempt: "old", Phase: "旧阶段", Reason: "旧原因"})
	s3Run(t)
	waitFor(t, func() bool { return s3Failure(t).Count == 1 })
	if f := s3Failure(t); f.Phase == "旧阶段" || strings.Contains(f.Reason, "旧原因") {
		t.Fatalf("把上一代裁判的故障套到了这一代头上：%+v", f)
	}
}

// 父进程自己的登记写不进去（run.json 被目录占着）：子裁判一次都起不来，也要停在三次、留下原因，停止照样有答复。
func TestSupervisorReportsUnwritableRunRecord(t *testing.T) {
	s3Home(t)
	task.Mk(task.Dir + "run.json")
	task.Put(task.Dir+"run.json/x", nil, 0o600) // 目录里有东西，原子改名也盖不掉
	s3Run(t)
	f := s3Held(t)
	if f.Role != "run" || f.Phase != "登记父进程" || s3Starts() != 0 {
		t.Fatalf("父进程登记失败，记录不对：%+v，起了 %d 次裁判", f, s3Starts())
	}
	task.Save(task.Dir+"in/s.json", task.Message{Op: "stop"})
	var why string
	waitFor(t, func() bool { return task.Read(task.Dir+"out/s.json", &why) })
	if !strings.Contains(why, "登记父进程") {
		t.Fatalf("停止的答复没说清卡在哪：%q", why)
	}
}

// 终端不读：第一屏卡在写上，后面再交多少屏都不该挡住交的人；恢复以后只看到最后一屏，不一屏一屏补。
func TestDisplayKeepsLatestPage(t *testing.T) {
	r, w, err := os.Pipe()
	task.Must(err)
	defer r.Close()
	show := Display(w)
	show(strings.Repeat("a", 1<<20) + "\n") // 比管道大得多，写者卡在这一屏上
	time.Sleep(50 * time.Millisecond)
	sent := make(chan struct{})
	go func() {
		for i := range 1000 {
			show("p" + task.Num(i) + "\n")
		}
		close(sent)
	}()
	select {
	case <-sent:
	case <-time.After(time.Second):
		w.Close()
		t.Fatal("终端不读，交屏的人被挡住了：一秒还没交完一千屏")
	}
	done := make(chan string)
	go func() {
		b, _ := io.ReadAll(r)
		done <- string(b)
	}()
	time.Sleep(300 * time.Millisecond)
	w.Close()
	out := <-done
	rest := strings.TrimLeft(out, "a\n")
	if rest != "p999\n" {
		t.Fatalf("恢复以后该只剩最后一屏 p999，看到的是：%.200q", rest)
	}
}

// 找回只管一次：按了找回、又失败满三次，还没答复父进程就断了，原件还在。新的父进程要认得这个请求已经用过，
// 补一句失败的答复、收掉原件，不能当成新的一次再清零重试，否则一个请求就变成无限重启。
func TestFindRetryRequestIsConsumedOnce(t *testing.T) {
	s3Home(t, "s3-fail")
	task.Save(task.Dir+"failure.json", Failure{Role: "judge", Phase: "重放", Reason: "坏了", At: task.Now(), Count: 3, Held: true, Retry: "f.json"})
	task.Save(task.Dir+"in/f.json", task.Message{Op: "find"})
	s3Run(t)
	var why string
	waitFor(t, func() bool { return task.Read(task.Dir+"out/f.json", &why) })
	waitFor(t, func() bool { _, err := os.Stat(task.Dir + "in/f.json"); return os.IsNotExist(err) })
	if !strings.Contains(why, "坏了") {
		t.Fatalf("找回失败的答复没说原因：%q", why)
	}
	time.Sleep(1500 * time.Millisecond)
	if f := s3Failure(t); s3Starts() != 0 || !f.Held || f.Count != 3 {
		t.Fatalf("用过的找回请求又清零重试了：起了 %d 次，%+v", s3Starts(), f)
	}
}
