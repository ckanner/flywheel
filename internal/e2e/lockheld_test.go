package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// 正式评审（第五轮）指出的两处，都在检查收尾这一片，和登记锁 jobs.lock 有关：
// F02 收尾拿不到这把锁，worker 和组长那一组一个信号都不发；F05 组长、worker 等这把锁等到放弃，原因只留在 job.out。
// 现场都用测试版的“停在某一步”（internal/task/fault.go 的 do: stop）摆出来，钉在事件上，不睡。

// pausedAt 等测试版把这个进程实例停在 name 那一步，返回它是谁。
func (l *lab) pausedAt(inst, name string) (v victim) {
	l.Helper()
	l.poll(inst+" 停在 "+name, func() bool {
		return json.Unmarshal([]byte(read(l.home+"/stopped")), &v) == nil && v.Pid > 0 && v.Born != 0
	})
	if v.Inst != inst || v.Name != name || born(v.Pid) != v.Born {
		l.fail("停住的不是要的那个：%+v", v)
	}
	return v
}

// lockJobs 拿住这件事的登记锁，返回放开的办法。
func (l *lab) lockJobs() (release func()) {
	l.Helper()
	f, err := os.OpenFile(l.home+"/tasks/"+l.task+"/jobs.lock", os.O_RDWR, 0)
	l.ok(err)
	l.poll("拿到登记锁", func() bool { return unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) == nil })
	return func() { f.Close() }
}

// F02：worker 拿着登记锁卡住了（停在锁里那一步，像盘挂住）。它和组长都是收得掉的：
// 按停止，拿不到锁也要照登记给它们各发一次信号；答复说清是哪把锁。
func TestStopSignalsJobWhoseLockIsStuck(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.book("check", rule{"when": "", "hold": "查着"})
		l.write(l.home+"/kill.json", `{"inst": "worker:check#1", "name": "command", "n": 1, "do": "stop"}`)
		l.open()
		v := l.pausedAt("worker:check#1", "command")
		var j s5Job
		l.poll("worker 登记了", func() bool {
			if all := l.s5Jobs("check"); len(all) == 1 {
				j = all[0]
			}
			return j.Worker.Pid == v.Pid
		})
		l.ok(os.Remove(l.home + "/kill.json"))
		f, err := os.OpenFile(l.home+"/tasks/"+l.task+"/jobs.lock", os.O_RDWR, 0)
		l.ok(err)
		if unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) == nil {
			l.fail("没摆成：停住的 worker 手里没有登记锁")
		}
		f.Close()
		code, out, _ := l.r4Timed("stop")
		l.poll("停止发过的信号收到了", func() bool {
			return born(j.Worker.Pid) != j.Worker.Born && born(j.Leader.Pid) != j.Leader.Born && len(remains(entry{Pgid: j.Leader.Pid, Leader: j.Leader.Born})) == 0
		})
		if code != 0 && !strings.Contains(out, "jobs.lock") {
			l.fail("停止没成，也没说是哪把锁：%s", out)
		}
		l.must("stop")
		l.poll("都退了", l.noRun)
		l.settled()
	})
}

// F05：组长等登记锁等到放弃（锁被别人拿着），原因不能只留在 job.out：裁判那边（事件或现状）要看得到原因或者去哪找。
func TestJobLockTimeoutReasonReachesJudge(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.oneReturn()
		l.write(l.home+"/kill.json", `{"inst": "job:check#1", "name": "register", "n": 1, "do": "stop"}`)
		l.open()
		v := l.pausedAt("job:check#1", "register") // 组长停在拿锁的前一步
		l.ok(os.Remove(l.home + "/kill.json"))
		release := l.lockJobs()
		l.ok(unix.Kill(v.Pid, unix.SIGCONT))
		l.poll("组长等锁等到放弃", func() bool { return born(v.Pid) != v.Born })
		release()
		outs, _ := filepath.Glob(l.home + "/tasks/" + l.task + "/rounds/*/check-*/out/job.out")
		if !slices.ContainsFunc(outs, func(f string) bool { return strings.Contains(read(f), "等待锁超时") }) {
			l.fail("没摆成：组长的 job.out 里没有等锁超时（%d 份）", len(outs))
		}
		events, state := l.home+"/tasks/"+l.task+"/events.jsonl", l.home+"/tasks/"+l.task+"/state.json"
		l.poll("组长等锁超时的原因到了裁判那里", func() bool {
			for _, f := range []string{events, state} {
				if s := read(f); strings.Contains(s, "jobs.lock") || strings.Contains(s, "job.out") {
					return true
				}
			}
			return false
		})
		l.untilWait("deliver")
		l.settled()
	})
}
