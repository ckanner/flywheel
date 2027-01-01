package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// 第 5 段：检查和排队敲门都在后台跑，裁判照常答话；登记里认得出是哪一次、哪一代裁判起的。

type s5Job struct {
	Gen, JudgeGen, Kind, Key, Phase string
	Leader, Worker                  struct {
		Pid  int   `json:"pid"`
		Born int64 `json:"born"`
	}
}

func (l *lab) s5Jobs(kind string) (all []s5Job) {
	files, _ := filepath.Glob(l.home + "/tasks/" + l.task + "/jobs/*.json")
	for _, f := range files {
		var j s5Job
		if json.Unmarshal([]byte(read(f)), &j) == nil && j.Kind == kind {
			all = append(all, j)
		}
	}
	return
}

func (l *lab) s5Events(kind string) int {
	return strings.Count(read(l.home+"/tasks/"+l.task+"/events.jsonl"), `"kind":"`+kind+`"`)
}

// s5QueueHung 摆成：codex 闲着，检查退回了一件事，裁判去排队敲门，排队的命令自己卡住。
func (l *lab) s5QueueHung() s5Job {
	l.Helper()
	l.book("turn", rule{"when": "start 1", "code": "甲"}, rule{"when": "fix build", "code": "乙"})
	l.book("check", rule{"when": "甲|", "fails": []string{"build"}, "texts": map[string]string{"build": "缺文件"}})
	l.write(l.dev+"/queue-hang", "")
	l.open()
	l.untilLog("排队的命令起来了", 1, ev("queue"))
	var j s5Job
	l.poll("排队的登记写着正在跑", func() bool {
		all := l.s5Jobs("queue")
		if len(all) == 1 {
			j = all[0]
		}
		return len(all) == 1 && j.Phase == "running"
	})
	return j
}

// 排队敲门的命令卡住了：裁判不陪它等，暂停、停止几秒内就有答复；答复的时候，那一组和 worker 都已经收掉、登记也没了。
func TestQueueDoesNotBlockControls(t *testing.T) {
	for _, op := range []string{"pause", "stop"} {
		t.Run(op, func(t *testing.T) {
			t.Parallel()
			l := newLab(t, "codex", "none")
			j := l.s5QueueHung()
			time.Sleep(300 * time.Millisecond) // 五十毫秒一眼：多看几眼，也不许再起一个
			if n := l.count(ev("queue")); n != 1 {
				l.fail("前一次还卡着，又起了排队：一共 %d 次", n)
			}
			code, out, took := l.r4Timed(op)
			if code != 0 || took > 4*time.Second {
				l.fail("排队的命令卡着，按 %s：%s 后退出 %d，%s", op, took, code, out)
			}
			if born(j.Leader.Pid) == j.Leader.Born || born(j.Worker.Pid) == j.Worker.Born || len(l.s5Jobs("queue")) != 0 {
				l.fail("答复了，排队的那一次还没收掉：组长 %d，worker %d，登记 %d 份", j.Leader.Pid, j.Worker.Pid, len(l.s5Jobs("queue")))
			}
			l.ok(os.Remove(l.dev + "/queue-hang"))
			if op == "pause" {
				l.must("resume")
				l.merge(expect{})
			}
			l.settled()
		})
	}
}

// 排队的命令一直不回来：到了 ms.hook 就算没敲到，再敲；不能当成敲到了。卡着的那个收掉。
func TestQueueTimeoutCountsAsMissing(t *testing.T) {
	t.Parallel()
	l := newLab(t, "codex", "none")
	l.spec["ms"].(map[string]int)["hook"] = 1500
	first := l.s5QueueHung()
	l.poll("到期算没敲到", func() bool { return l.s5Events("missing") > 0 })
	if n := l.s5Events("sent"); n != 0 {
		l.fail("一次都没排进去，却记了 %d 次敲到了", n)
	}
	l.poll("卡着的那一次收掉了", func() bool {
		return born(first.Leader.Pid) != first.Leader.Born && born(first.Worker.Pid) != first.Worker.Born
	})
	l.ok(os.Remove(l.dev + "/queue-hang"))
	l.merge(expect{})
	l.settled()
}

// 排队卡着的时候代码变了：那封信作废，排的那一次也跟着作废收掉。放开以后，只有新的那次敲门算数。
func TestLateQueueDoesNotMarkNewKnock(t *testing.T) {
	t.Parallel()
	l := newLab(t, "codex", "none")
	old := l.s5QueueHung()
	l.write(l.tree+"/code.txt", "你改的")
	l.poll("旧的那次收掉了，又给新的信排了一次", func() bool {
		all := l.s5Jobs("queue")
		return born(old.Worker.Pid) != old.Worker.Born && len(all) == 1 && all[0].Gen != old.Gen && all[0].Key != old.Key && all[0].Phase == "running"
	})
	if n := l.s5Events("sent"); n != 0 {
		l.fail("一次都没排进去，却记了 %d 次敲到了", n)
	}
	l.ok(os.Remove(l.dev + "/queue-hang"))
	l.merge(expect{})
	letter, _, _ := strings.Cut(old.Key, "/")
	for _, e := range l.log() {
		if e.Ev == "turn" && strings.Contains(e.Text, "inbox/"+letter+".md") {
			l.fail("作废的那次敲门，放开以后还是送到了：%s", e.Text)
		}
	}
	l.settled()
}

// 检查没有执行期限：登记只管到起来为止，跑得比哪个期限都久也不能杀，跑完照样收结果，只跑一次。
func TestCheckHasNoExecutionDeadline(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		ms := l.spec["ms"].(map[string]int)
		// 登记期限（ms.job）设得短，跑过它好几倍：误把登记期限沿用到执行上，这里就会被杀（第五轮评审 G-F36）
		ms["hook"], ms["git"], ms["rex"], ms["job"] = 1000, 3000, 1000, 1500
		l.book("check", rule{"when": "", "hold": "查很久"})
		l.open()
		l.untilLog("查着", 1, holding("查很久"))
		check := l.find1(func(e entry) bool { return e.Ev == "job" })
		time.Sleep(5 * time.Second)
		if n := l.count(ev("job")); n != 1 || born(check.Pid) != check.Born {
			l.fail("检查跑得久，被杀了重来：起了 %d 次，原来那个 %d 还在=%v", n, check.Pid, born(check.Pid) == check.Born)
		}
		l.release("查很久")
		l.merge(expect{})
		l.settled()
	})
}

// s5Freeze 让一个进程停在那里不动，号和出生时间都对得上才动手。
func (l *lab) s5Freeze(pid int, wasBorn int64) {
	l.Helper()
	if pid <= 0 || wasBorn == 0 || born(pid) != wasBorn {
		l.fail("要停住的进程 %d 对不上", pid)
	}
	l.ok(unix.Kill(pid, unix.SIGSTOP))
}

// 收得掉组、收不掉 worker：停止不能说好了，要说清剩的是 worker、登记留着；收得动了再停一次才算完。
func TestStopNamesUnkillableWorker(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		unkillable := l.useStubborn()
		l.book("check", rule{"when": "", "hold": "查着"})
		l.open()
		l.untilLog("查着", 1, holding("查着"))
		var j s5Job
		l.poll("正在跑", func() bool {
			all := l.s5Jobs("check")
			if len(all) == 1 {
				j = all[0]
			}
			return j.Phase == "running"
		})
		unkillable("refused", entry{Pgid: j.Worker.Pid}) // worker 自成一组
		// worker 是先在登记锁里写下“在跑”、写完才放锁。趁它还拿着锁停住它，停止只能报等锁超时，说不出剩的是 worker：
		// 那是另一种卡法，这里要的是卡在锁外面。等锁空出来再停
		l.poll("worker 放开登记锁", func() bool {
			f, err := os.OpenFile(l.home+"/tasks/"+l.task+"/jobs.lock", os.O_RDWR, 0)
			if err != nil {
				return false
			}
			defer f.Close()
			return unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) == nil // 关掉文件就放开了
		})
		// worker 平时一断线就自己退：让它停在那里，像卡在盘上一样
		l.s5Freeze(j.Worker.Pid, j.Worker.Born)
		code, out, _ := l.r4Timed("stop")
		// 要点名是这个 worker（号），一句笼统的“等 worker 收尾超时”不算（第五轮评审 G-F34）
		if code != 4 || !strings.Contains(out, "worker") || !strings.Contains(out, strconv.Itoa(j.Worker.Pid)) {
			l.fail("worker %d 收不掉，按停止答的是退出 %d：%s", j.Worker.Pid, code, out)
		}
		if len(l.s5Jobs("check")) != 1 {
			l.fail("worker 还在，登记却没了")
		}
		l.ok(os.Remove(l.home + "/unkillable"))
		l.must("stop")
		if born(j.Worker.Pid) == j.Worker.Born || len(l.s5Jobs("check")) != 0 {
			l.fail("收得动了、又停了一次，还没收掉")
		}
		l.poll("都退了", l.noRun)
		l.settled()
	})
}
