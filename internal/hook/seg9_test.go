package hook

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/leftover"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 第 9 段：叫醒由一个脱离出去的进程办。每一趟有自己的号，先登记再起；结果只算那一趟的。

func s9Home(t *testing.T, block string) {
	t.Helper()
	t.Setenv("FW_HOME", t.TempDir())
	t.Setenv("FW_HOST", "rex")
	t.Setenv("REX_SERVER", "private-test")
	t.Setenv("REX_BLOCK", "")
	task.Init("hook", "T1")
	t.Setenv("FW_REX", task.Home+"/simulator")
	task.Mk(task.Dir + "in")
	task.Put(os.Getenv("FW_REX"), []byte("#!/bin/sh\ncase \"$2 $3\" in\n  \"ls --json\") echo '{\"sessions\":[{\"session_id\":\"s\"}]}' ;;\n  \"block ls\") "+block+" ;;\n  *) echo \"$2\" >> \"$FW_HOME/actions\"; exit 1 ;;\nesac\n"), 0o700)
	h := host.FromEnv()
	h.Register()
	h.Session, h.Blocks["run"] = "s", "wheel"
	h.Save()
}

func s9Settle(t *testing.T, d *Delivery) (waiting string, err error) {
	t.Helper()
	for end := time.Now().Add(40 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if waiting, err = d.Check(); waiting != "" || err != nil {
			return waiting, err
		}
	}
	t.Fatalf("四十秒没有结果：%+v", readWake())
	return "", nil
}

// 上一趟查不清格子、失败了；这一趟确认是你关的。不能把上一趟的失败说成这一趟的。
func TestWakeIgnoresOldFailure(t *testing.T) {
	s9Home(t, `if test -e "$FW_HOME/broken"; then exit 1; fi; echo '{"blocks":[]}'`)
	task.Put(task.Home+"/broken", nil, 0o600)
	if _, err := s9Settle(t, new(Delivery)); err == nil {
		t.Fatal("没摆成要验的样子：头一趟该失败")
	}
	first := readWake()
	task.Remove(task.Home + "/broken")
	waiting, err := s9Settle(t, new(Delivery))
	if now := readWake(); err != nil || !strings.Contains(waiting, "已关闭") || now.Gen == first.Gen || now.Reason != "" {
		t.Errorf("第二趟说的是 %q %v，登记 %+v", waiting, err, now)
	}
}

// 有人一直拿着 host.lock，或者 Rex 一直不回话：叫醒的进程等满 ms.wake 就走、留下原因，不一直挂着。
func TestWakeDeadlineEndsWithReason(t *testing.T) {
	for _, what := range []string{"锁", "Rex"} {
		reply := `echo '{"blocks":[{"block_id":"wheel"}]}'`
		if what == "Rex" { // 查询自己卡住，还起了一个孩子：记下两个的号
			reply = `sleep 120 & echo $! > "$FW_HOME/rex-child"; echo $$ > "$FW_HOME/rex-query"; exec sleep 120`
		}
		s9Home(t, reply)
		spec := task.Spec{}
		spec.MS.Wake, spec.MS.Rex = 600, 90000 // 等到 Rex 自己的期限就错了，s9Settle 只等四十秒
		if what == "Rex" {
			spec.MS.Wake = 8000 // 假 Rex 是个新脚本，头一次起得慢：600 毫秒里它可能连自己的号都没记下
		}
		task.Save(task.Dir+"spec.json", spec)
		release := func() {}
		if what == "锁" {
			f := proc.MustLock(task.Dir+"host.lock", time.Time{})
			release = func() { f.Close() }
		}
		at := time.Now()
		_, err := s9Settle(t, new(Delivery))
		if w := readWake(); err == nil || w.Phase != "failed" || w.Reason == "" {
			t.Errorf("%s：等满了没说清：%v 后 %v %+v", what, time.Since(at), err, w)
		}
		if what == "Rex" { // 叫醒的不再等它，就要把那条只读查询连同后代收掉，有期限（第五轮 X02）
			s9Gone(t, "只读 Rex 查询", task.Home+"/rex-query")
			s9Gone(t, "只读 Rex 查询起的孩子", task.Home+"/rex-child")
		}
		release()
	}
}

// 叫醒的那个进程崩了：报错要留得下来，不能什么都看不到。
func TestWakeCrashIsKept(t *testing.T) {
	s9Home(t, `echo '{"blocks":[{"block_id":"wheel"}]}'`)
	t.Setenv("FW_WAKE_CRASH", "yes")
	d := new(Delivery)
	if _, err := s9Settle(t, d); err == nil {
		t.Fatal("叫醒的进程崩了，却没说失败")
	}
	kept := false
	files, _ := os.ReadDir(task.Dir)
	for _, f := range files {
		b, _ := os.ReadFile(task.Dir + f.Name())
		kept = kept || strings.Contains(string(b), "故意崩一次")
	}
	if !kept {
		t.Error("叫醒的进程崩了，报错在数据目录里哪儿都找不到")
	}
}

// Rex 断了一小会儿，头一趟没叫成；人还在等，好了以后要再叫一趟，不能守着头一趟的失败等到底。
func TestWakeRetriesAfterPassingFailure(t *testing.T) {
	s9Home(t, `if test -e "$FW_HOME/broken"; then exit 1; fi; echo '{"blocks":[]}'`)
	task.Put(task.Home+"/broken", nil, 0o600)
	d := new(Delivery)
	if _, err := s9Settle(t, d); err == nil {
		t.Fatal("没摆成要验的样子：头一趟该失败")
	}
	task.Remove(task.Home + "/broken")
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if waiting, err := d.Check(); err == nil && strings.Contains(waiting, "已关闭") {
			return
		}
	}
	t.Errorf("Rex 好了五秒，同一个人还在等，却一直拿头一趟的失败回他：%+v", readWake())
}

// s9Hook 真的跑一次停下的钩子。
func s9Hook(t *testing.T) error {
	t.Helper()
	r := proc.Self()
	r.SeatGen = "dev1"
	task.Save(Path("dev", 1), proc.Client{Record: r, Launch: 1})
	t.Setenv("FW_PID", task.Num(r.PID))
	t.Setenv("FW_SEAT_GEN", string(r.SeatGen))
	t.Setenv("FW_LAUNCH", "1")
	t.Setenv("FW_SEAT", "dev")
	in := task.Home + "/stdin"
	task.Put(in, []byte(`{}`), 0o600)
	f, err := os.Open(in)
	task.Must(err)
	defer f.Close()
	stdin := os.Stdin
	os.Stdin = f
	defer func() { os.Stdin = stdin }()
	return task.Try(func() { Hook("stop") })
}

// 钩子头一趟没叫成（Rex 断了一小会儿），它自己还有时间：接着叫，信只投一封。
func TestHookRetriesPassingWakeFailure(t *testing.T) {
	s9Home(t, `if test ! -e "$FW_HOME/once"; then touch "$FW_HOME/once"; exit 1; fi; echo '{"blocks":[]}'`)
	task.Config.MS.Hook = 6000
	if err := s9Hook(t); err != nil {
		t.Errorf("Rex 只断了一下，钩子却报错退出：%v", err)
	}
	if w := readWake(); w.Phase != "closed" {
		t.Errorf("没有再叫一趟：%+v", w)
	}
	if mail, _ := task.List("in"); len(mail) != 1 {
		t.Errorf("收件夹里有 %d 封信，该留着那一封", len(mail))
	}
}

// 你关了那一格、或者停着等你：说一次就够，不再一趟趟地叫。
func TestClosedOrHeldStopsWakeRetries(t *testing.T) {
	for _, what := range []string{"closed", "held"} {
		reply := `echo '{"blocks":[]}'`
		if what == "held" {
			reply = `echo '{"blocks":[{"block_id":"wheel"}]}'`
		}
		s9Home(t, reply)
		if what == "held" { // 父的在场，停着等你
			task.Save(task.Dir+"failure.json", proc.Failure{Role: "judge", Phase: "轮询", Reason: "坏了", Count: 3, Held: true, At: task.Now()})
			lock := proc.MustLock(task.Dir+"host.lock", time.Time{})
			go func() { // 叫醒的进程起来以后，父的才报到
				for readWake().Phase != "starting" {
					time.Sleep(5 * time.Millisecond)
				}
				task.Save(task.Dir+"run.json", proc.RunRecord{Record: proc.Self(), Gen: "p1", Since: task.Now()})
				lock.Close()
			}()
		}
		d := new(Delivery)
		waiting, err := s9Settle(t, d)
		first := readWake()
		if err != nil || waiting == "" || first.Phase != what {
			t.Errorf("%s：%q %v %+v", what, waiting, err, first)
		}
		os.Remove(task.Dir + "run.json")
		for end := time.Now().Add(1500 * time.Millisecond); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			d.Check()
		}
		if now := readWake(); now.Gen != first.Gen {
			t.Errorf("%s：已经有结论，又叫了一趟", what)
		}
	}
}

// 日志满了就换一份，最多留两份；原因里说得出去哪看。
func TestWakeLogRotates(t *testing.T) {
	s9Home(t, `echo '{"blocks":[{"block_id":"wheel"}]}'`)
	t.Setenv("FW_WAKE_CRASH", "yes")
	log := task.Dir + "wake.out"
	task.Put(log, []byte(strings.Repeat("旧", 1<<20/3+1)), 0o600)
	task.Put(log+".1", []byte("更旧"), 0o600)
	if _, err := s9Settle(t, new(Delivery)); err == nil || !strings.Contains(err.Error(), log) {
		t.Errorf("没说去哪看：%v", err)
	}
	now, _ := os.ReadFile(log)
	before, _ := os.ReadFile(log + ".1")
	if !strings.Contains(string(now), "故意崩一次") || len(now) > 1<<20 || !strings.HasPrefix(string(before), "旧旧") {
		t.Errorf("日志没换对：现在 %d 字节，上一份 %d 字节", len(now), len(before))
	}
	if files, _ := filepath.Glob(log + "*"); len(files) != 2 {
		t.Errorf("留了 %v", files)
	}
}

// s9Gone：号记在 path 里的那个进程，三秒（ExitWait）内要不在。记号的时候它已经退了也算不在。
func s9Gone(t *testing.T, what, path string) {
	t.Helper()
	b, err := os.ReadFile(path)
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 0 {
		t.Errorf("没摆成：%s的号没记下（%v）", what, err)
		return
	}
	was := proc.Lookup(pid).Born
	for end := time.Now().Add(proc.ExitWait); was != 0 && proc.Lookup(pid).Born == was; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Errorf("叫醒的已经不等了，%s %d 过了 %v 还活着", what, pid, proc.ExitWait)
			proc.Record{PID: pid, Born: was}.Kill(false, time.Now().Add(time.Second))
			return
		}
	}
}

// 任务目录被删了（事情收掉了），还在路上的叫醒进程办完以后不能把它又建出来：写结论不建父目录，
// 目录、锁、这一趟的编号对不上就不写（第五轮评审 G-F09；整套里每一遍都留下一个只有 wake.json 的目录）。
func TestWakeDoesNotRecreateRemovedTask(t *testing.T) {
	s9Home(t, `echo '{"blocks":[{"block_id":"wheel"}]}'`)
	spec := task.Spec{}
	spec.MS.Wake = 600
	task.Save(task.Dir+"spec.json", spec)
	held := proc.MustLock(task.Dir+"host.lock", time.Time{}) // 叫醒的那一趟卡在这把锁上
	d := new(Delivery)
	if _, err := d.Check(); err != nil {
		t.Fatal(err)
	}
	var waker []leftover.Proc
	for end := time.Now().Add(10 * time.Second); len(waker) == 0; time.Sleep(10 * time.Millisecond) {
		if gen := readWake().Gen; gen != "" {
			waker = leftover.Find(string(gen))
		}
		if time.Now().After(end) {
			t.Fatalf("没摆成：叫醒的那一趟没起来（%+v）", readWake())
		}
	}
	if err := os.RemoveAll(task.Dir); err != nil {
		t.Fatal(err)
	}
	held.Close()
	for end := time.Now().Add(10 * time.Second); slices.ContainsFunc(waker, func(p leftover.Proc) bool { return leftover.Born(p.Pid) == p.Born }); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			leftover.Kill(waker)
			t.Fatal("叫醒的那一趟十秒还没走")
		}
	}
	if _, err := os.Stat(task.Dir); !os.IsNotExist(err) {
		var left []string
		filepath.Walk(task.Dir, func(path string, _ os.FileInfo, _ error) error { left = append(left, path); return nil })
		t.Errorf("任务目录删了，叫醒的那一趟办完又建出来：%v", left)
	}
}
