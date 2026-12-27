package hook

import (
	"github.com/ckanner/flywheel/internal/leftover"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 叫醒是另起一个进程办的，起的就是测试自己这个程序。
func TestMain(m *testing.M) {
	if len(os.Args) == 4 && os.Args[1] == "--wake" {
		task.Init("wake", os.Args[2])
		if os.Getenv("FW_WAKE_CRASH") != "" {
			panic("故意崩一次")
		}
		RunWake(task.Generation(os.Args[3]), nil)
		return
	}
	os.Exit(leftover.Run(m.Run)) // 收场核对：这一次起过的进程，跑完一个都不许剩
}

// 钩子叫醒裁判：格子确实关了，是你关的，安静退出；列不出来是另一回事，要报错、留下原因。两种都不许开格。
func TestWakeFailureIsNotClosedPane(t *testing.T) {
	for _, broken := range []bool{false, true} {
		t.Setenv("FW_HOME", t.TempDir())
		t.Setenv("FW_HOST", "rex")
		t.Setenv("REX_SERVER", "private-test")
		t.Setenv("REX_BLOCK", "")
		t.Setenv("FW_LAUNCH", "1")
		t.Setenv("FW_SEAT", "dev")
		task.Init("hook", "T1")
		r := proc.Self()
		r.SeatGen = "dev1"
		task.Save(Path("dev", 1), proc.Client{Record: r, Launch: 1})
		t.Setenv("FW_PID", task.Num(r.PID))
		t.Setenv("FW_SEAT_GEN", string(r.SeatGen))
		t.Setenv("FW_REX", task.Home+"/simulator")
		task.Mk(task.Dir + "in")
		reply := `echo '{"blocks":[]}'`
		if broken {
			reply = "exit 1"
		}
		task.Put(os.Getenv("FW_REX"), []byte(`#!/bin/sh
test "$REX_SERVER" = private-test && test "$1" = --autostart=false || exit 1
case "$2 $3" in
  "ls --json") echo '{"sessions":[{"session_id":"s"}]}' ;;
  "block ls") `+reply+` ;;
  *) echo "$2" >> "$FW_HOME/actions"; exit 1 ;;
esac
`), 0o700)
		h := host.FromEnv()
		h.Register()
		h.Session, h.Blocks["run"] = "s", "wheel"
		h.Save()
		task.Config.MS.Hook = 10000 // 机器忙的时候起一条命令也要一两秒
		in := task.Home + "/stdin"
		task.Put(in, []byte(`{}`), 0o600)
		f, err := os.Open(in)
		task.Must(err)
		stdin := os.Stdin
		os.Stdin = f
		err = task.Try(func() { Hook("stop") })
		os.Stdin = stdin
		f.Close()
		// The hook can reach its own deadline after observing a failed
		// attempt and starting the next one. That generation owns the
		// lock independently. Check its actual final result as well.
		why := readWake()
		for end := time.Now().Add(task.HookWait()); why.Phase == "starting" && time.Now().Before(end); {
			time.Sleep(20 * time.Millisecond)
			current := readWake()
			if !current.Gen.Matches(why.Gen) {
				t.Fatal("叫醒登记被另一趟替换")
			}
			why = current
		}
		if broken && (err == nil || why.Phase != "failed" || !strings.Contains(why.Reason, "Rex 查询")) {
			t.Errorf("列不出格子，钩子没说：报错 %v，留下的原因 %q", err, why.Reason)
		}
		if !broken && (err != nil || why.Phase != "closed" || why.Reason != "") {
			t.Errorf("格子确实是关了的，钩子却当成出错：%v %q", err, why.Reason)
		}
		if b, _ := os.ReadFile(task.Home + "/actions"); len(b) != 0 {
			t.Errorf("查不清=%v，钩子开关了格子：%s", broken, b)
		}
	}
}

// 等着的钩子登记坏了：敲门不能当它不存在，也不能顺手删掉，要报出来。
func TestUnreadableWaiterIsPreserved(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	task.Init("judge", "T1")
	task.Mk(task.Dir + "wait")
	path := task.Dir + "wait/x.json"
	for _, text := range []string{"{", `{"pid":0}`} {
		task.Put(path, []byte(text), 0o600)
		err := task.Try(func() { latestWaiter(proc.Self()) })
		if err == nil || !strings.Contains(err.Error(), path) {
			t.Errorf("登记是 %q，没报出来：%v", text, err)
		}
		if b, _ := os.ReadFile(path); string(b) != text {
			t.Errorf("登记是 %q，被动过了：%q", text, b)
		}
	}
}
