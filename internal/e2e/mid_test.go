package e2e

import (
	"os"
	"strings"
	"testing"
	"time"
)

// 中途评审（2026-12-21）查出来的：新加的“等不及就算失败”，在机器忙、起得慢的时候会误停。

// midSlow 换一版 fw：FW_HOME/mid-slow 在的时候，裁判在接过收件之前多用六秒（删大副本、收旧组就是这样慢）。
func (l *lab) midSlow() {
	l.r4Use(r4OverlayFw(l.T, "mid-slow", "../../cmd/fw/judge.go", `	status.Enter("认领信箱")`,
		`	status.Enter("认领信箱"); if _, e := os.Stat(task.Home + "/mid-slow"); e == nil { time.Sleep(6 * time.Second) }`))
}

// midStopped 核对停止真的做到了：答复是好，客户端、裁判都不在，也没被标成故障。
func (l *lab) midStopped(code int, out string, took time.Duration) {
	l.Helper()
	if code != 0 {
		l.fail("按停止，%s 后退出 %d：%s（客户端 %d 还在不在：%v；故障 %+v）", took, code, out, l.clientPid(), l.clientPid() != 0, l.s3Failure())
	}
	if pid := l.clientPid(); pid != 0 {
		l.fail("停止说好了，客户端 %d 还活着", pid)
	}
	if f := l.s3Failure(); f.Held {
		l.fail("停好了，却标成了故障：%+v", f)
	}
	l.poll("都退了", l.noRun)
	os.Remove(l.home + "/mid-slow")
	l.settled()
}

// M02：裁判好好的，只是起得慢。这时按停止：父进程不替它答，等它接过去真的停掉。
func TestStopWaitsForSlowJudge(t *testing.T) {
	s3Doors(t, func(t *testing.T, l *lab) {
		l.midSlow()
		l.r4Idle()
		l.write(l.home+"/mid-slow", "")
		_, old := l.runs()
		l.s3KillJudge()
		l.poll("父进程重起了一个裁判", func() bool { _, j := l.runs(); return j != 0 && j != old })
		l.midStopped(l.r4Timed("stop"))
	})
}

// 起得慢本身不算失败：没人按停止，慢几回也不能停下来叫人。
func TestSlowJudgeIsNotAFailure(t *testing.T) {
	s3Doors(t, func(t *testing.T, l *lab) {
		l.midSlow()
		l.r4Idle()
		l.write(l.home+"/mid-slow", "")
		l.s3KillJudge()
		l.poll("慢慢起来了", func() bool { return l.s3Failure().Recovered != 0 })
		// 看总数：第一封信办完算往前走，它落在杀之前还是杀之后不一定，Count 就可能是 1，也可能又清成了 0。
		if f := l.s3Failure(); f.Held || f.Total != 1 {
			l.fail("只崩了一次、起得慢，故障记成了 %+v", f)
		}
		l.ok(os.Remove(l.home + "/mid-slow"))
		l.must("stop")
		l.poll("都退了", l.noRun)
		l.settled()
	})
}

// M02 的另一半：裁判只崩了一次，父进程正隔一秒再起它。这时按停止：马上起来把它停掉，不是答一句没做到。
func TestStopDuringBackoffReallyStops(t *testing.T) {
	s3Doors(t, func(t *testing.T, l *lab) {
		l.r4Idle()
		l.s3KillJudge()
		l.midStopped(l.r4Timed("stop"))
	})
}

// M03：别人拿着 host.lock 几秒（Rex 慢，开格的还没写完）。裁判等得及就接着走；真等不到，说清是等哪把锁，
// 不能说成进程组没收完。
func TestSlowHostLockIsNotAFault(t *testing.T) {
	s3Doors(t, func(t *testing.T, l *lab) {
		l.r4Idle()
		path := l.home + "/tasks/" + l.task + "/host.lock"
		release := l.flock(path)
		l.s3KillJudge()
		time.Sleep(6 * time.Second)
		if s := l.state(); len(s.Held) != 0 {
			l.fail("host.lock 被人拿了几秒，就停下来了：%v %s", s.Held, s.Line)
		}
		release()
		l.poll("放开以后接着走", func() bool { return l.s3Failure().Recovered != 0 })
		release = l.flock(path)
		l.s3KillJudge()
		s := l.until("一直等不到，停下来说", func(s status) bool { return s.NeedsYou })
		release()
		_, all := l.ctl("state")
		if !strings.Contains(all, "host.lock") || strings.Contains(s.Line, "进程组") {
			l.fail("没说清等的是哪把锁：%s", s.Line)
		}
		l.must("resume")
		l.must("stop")
		l.poll("都退了", l.noRun)
		l.settled()
	})
}

// M06：你按了暂停，后来裁判连崩三次停下。屏幕上该让你按不解除暂停的那一个。
func TestHeldHintKeepsPause(t *testing.T) {
	s3Doors(t, func(t *testing.T, l *lab) {
		l.r4Idle()
		l.must("pause")
		l.s3CrashHeld()
		var out string
		l.poll("屏幕上说停了、该按什么", func() bool {
			out = read(l.home + "/tasks/" + l.task + "/run.out")
			return strings.Contains(out, "fw ctl ")
		})
		if strings.Contains(out, "fw ctl resume") || !strings.Contains(out, "fw ctl find") {
			l.fail("停了自动重启，提示你按的是：%s", out[strings.LastIndex(out, "fw ctl "):])
		}
		if code, why, _ := l.r4Timed("pause"); code == 0 || !strings.Contains(why, "find") {
			l.fail("裁判起不来时按别的，退出 %d，没说该按哪个：%s", code, why)
		}
		l.must("find")
		l.must("stop")
		l.poll("都退了", l.noRun)
		l.settled()
	})
}

// M07：run.json 读不出来，真的敲 fw ctl stop：不能一句“读不出”就走，停止要投得进去、有结果。
func TestStopWithUnreadableRunRecord(t *testing.T) {
	s3Doors(t, func(t *testing.T, l *lab) {
		l.r4Idle()
		path := l.home + "/tasks/" + l.task + "/run.json"
		good := read(path)
		l.Cleanup(func() { // 不管过没过，收场前都放回去：收场靠它认人
			if st, err := os.Stat(path); err == nil && st.IsDir() {
				os.RemoveAll(path)
				os.WriteFile(path, []byte(good), 0o600)
			}
		})
		l.ok(os.Remove(path))
		l.ok(os.MkdirAll(path+"/占着", 0o700))
		code, out, took := l.r4Timed("stop")
		if code != 0 && code != 4 || took > 9*time.Second {
			l.fail("run.json 读不出来，按停止：%s 后退出 %d，%s", took, code, out)
		}
		l.ok(os.RemoveAll(path))
		if code != 0 {
			if !strings.Contains(out, "run.json") {
				l.fail("没停成，也没说是因为 run.json：%s", out)
			}
			l.write(path, good)
			l.must("stop")
		}
		l.poll("都退了", l.noRun)
		l.poll("客户端也退了", func() bool { return l.clientPid() == 0 })
		l.settled()
	})
}

// 做选择表时看到的：座位起来得慢（机器忙），一秒多还没登记，不能当成“一起来就退”再开一个，更不能连着三次停下来叫人。
func TestSlowSeatIsNotAnEarlyExit(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.r4Use(r4OverlayFw(t, "slow-seat", "../hook/seat.go", "	task.Must(os.Chdir(task.Config.Tree))\n",
			"	if f, e := os.OpenFile(task.Home+\"/seats-started\", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600); e == nil {\n		f.WriteString(\"x\")\n		f.Close()\n	}\n	time.Sleep(4 * time.Second)\n	task.Must(os.Chdir(task.Config.Tree))\n"))
		l.oneReturn()
		l.open()
		l.untilLog("慢慢起来、办完了第一封信", 1, ev("did"))
		if n := len(read(l.home + "/seats-started")); n != 1 {
			l.fail("座位只是起得慢，一共起了 %d 个", n)
		}
		if n := l.s5Events("early.exit"); n != 0 {
			l.fail("座位只是起得慢，记了 %d 次早退", n)
		}
		l.merge(expect{})
		l.settled()
	})
}
