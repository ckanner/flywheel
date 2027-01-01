package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// 交回前五遍整套里撞上的一次（裁判父子都被杀，300 次里漏了 2 次），和顺着它查出来的同一类（J01–J03）：
// 裁判父子都没了、也没人去叫，检查的那一组谁来收。worker 是这时候唯一能自己收的那一位；
// 它被别人先撤掉、或者自己没收就退了，检查和它起的子进程就一直跑到下次有人叫起飞轮。
// 下面每一个都不叫 find，三秒内那一组要空，和 TestBusyBothKilled 一样（三秒见 docs/steps/1a-1.md）。
// 停点都钉在事件上（worker 没了、检查命令没了、拿到了锁），不睡；改完的程序走不到旧的先后，也照样要过。

// orphanRuns 在两扇门上各来 tries 次：检查正忙着起子进程、worker 在跑的时候，用 strike 弄没父子裁判。
// strike 返回以后父子都该没了；它可以返回一个收场的函数，核对完再调。
func orphanRuns(t *testing.T, tries int, strike func(l *lab, g entry, w s5Job) (after func())) {
	t.Helper()
	c := new(tally)
	t.Run("门", func(t *testing.T) { // 两扇门一起跑，都跑完再算
		for _, door := range []string{"claude", "codex"} {
			t.Run(door, func(t *testing.T) {
				t.Parallel()
				l := newLab(t, door, "none")
				l.book("check", rule{"when": "", "busy": "self", "hold": "一直不放"})
				l.open()
				for i := range tries {
					g := l.busyGroup("job", i+1)
					w := l.runningWorker(g)
					after := strike(l, g, w)
					c.empty(g, func() string { return l.jobTrail(g) })
					if after != nil {
						after()
					}
					l.must("find")
				}
				l.settled()
			})
		}
	})
	c.report(t, 2*tries)
}

// runningWorker 是组长为 g 的那件检查的登记，等到 worker 说“在跑”。
func (l *lab) runningWorker(g entry) (w s5Job) {
	l.Helper()
	l.poll("worker 在跑", func() bool {
		for _, j := range l.s5Jobs("check") {
			if j.Leader.Pid == g.Pgid {
				w = j
			}
		}
		return w.Phase == "running"
	})
	return w
}

func workerGone(g entry, w s5Job) bool  { return born(w.Worker.Pid) != w.Worker.Born }
func commandGone(g entry, w s5Job) bool { return born(g.Pid) != g.Born }

// cleanerKilled 先杀父子里的一个（first），剩下那个就去收检查；盯着 now，那一下一到就杀它（收的那个）。
// 打中（那一下已经到了、组里还有人、收的那个也没了）记一次。
func cleanerKilled(parentFirst bool, now func(g entry, w s5Job) bool, hits *atomic.Int32) func(l *lab, g entry, w s5Job) func() {
	return func(l *lab, g entry, w s5Job) func() {
		parent, judge := l.runs()
		pb, jb := born(parent), born(judge)
		if parent <= 0 || judge <= 0 || pb == 0 || jb == 0 {
			l.fail("父子没有都在：%d %d", parent, judge)
		}
		first, cleaner, cb := judge, parent, pb
		if parentFirst {
			first, cleaner, cb = parent, judge, jb
		}
		unix.Kill(first, unix.SIGKILL)
		for end := time.Now().Add(5 * time.Second); !now(g, w) && time.Now().Before(end); { // 盯着看，不睡
		}
		if born(cleaner) == cb {
			unix.Kill(cleaner, unix.SIGKILL)
		}
		if now(g, w) && len(remains(g)) > 0 {
			hits.Add(1)
		}
		l.poll("父子都没了", func() bool { return born(parent) != pb && born(judge) != jb })
		return nil
	}
}

// mustHit：这一种时机在现在的程序上一定走得到，一次都没打中，就是什么都没验到，不算过（第五轮中途评审 Q07）。
// “worker 刚没、组里还有人”在先收组、后收 worker 的程序上本来就到不了，不要求。
func cleanerTest(t *testing.T, parentFirst bool, now func(g entry, w s5Job) bool, what string, mustHit bool) {
	var hits atomic.Int32
	orphanRuns(t, 10, cleanerKilled(parentFirst, now, &hits))
	t.Logf("20 次里打中%s %d 次", what, hits.Load())
	if mustHit && hits.Load() == 0 && !t.Failed() {
		t.Errorf("20 次一次都没打中%s：这一遍什么都没验到", what)
	}
}

// J01：父的先没了，子的发现自己成了孤儿，退出前去收检查：现在是先收 worker；worker 刚没，子的也被杀了。
func TestCleanerKilledAfterWorkerSignal(t *testing.T) {
	cleanerTest(t, true, workerGone, "“worker 刚没、组里还有人”", false)
}

// J01：同上，杀在检查命令刚没的那一下：先收组的话，正是收组的半中间，worker 还该在。
func TestCleanerKilledDuringGroupDrain(t *testing.T) {
	cleanerTest(t, true, commandGone, "“检查命令刚没、组里还有人”", true)
}

// J01：子的先没了，父的重启以前去扫组（Sweep），走的是同一段收尾；收到一半，父的也被杀了。两种时机都来。
func TestParentSweepKilledDuringHandover(t *testing.T) {
	t.Run("worker刚没", func(t *testing.T) { cleanerTest(t, false, workerGone, "“worker 刚没、组里还有人”", false) })
	t.Run("检查命令刚没", func(t *testing.T) {
		cleanerTest(t, false, commandGone, "“检查命令刚没、组里还有人”", true)
	})
}

// J02：父子都没了，worker 要收组，可登记锁正被别人拿着（另一件事的组长、另一个清理者都会拿）。
// 等这把锁不能把收组的期限都花掉、最后还撤了自己：锁一直不放，三秒内那一组也要空。
func TestWorkerDisconnectDoesNotWaitForOtherJob(t *testing.T) {
	orphanRuns(t, 3, func(l *lab, g entry, w s5Job) func() {
		f, err := os.OpenFile(l.home+"/tasks/"+l.task+"/jobs.lock", os.O_RDWR, 0)
		l.ok(err)
		l.poll("拿到登记锁", func() bool { return unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) == nil })
		l.killBoth()
		return func() { f.Close() } // 核对完才放
	})
}

// J03：父子都没了，worker 要收组，可结果写不进登记（登记目录写不了）。收组不以写盘成功为前提。
func TestWorkerCleansBeforeSavingFailure(t *testing.T) {
	orphanRuns(t, 3, func(l *lab, g entry, w s5Job) func() {
		dir := l.home + "/tasks/" + l.task + "/jobs"
		st, err := os.Stat(dir)
		l.ok(err)
		l.ok(os.Chmod(dir, 0o500))
		l.killBoth()
		return func() { l.ok(os.Chmod(dir, st.Mode().Perm())) } // 核对完再还原，让下一任照常收登记
	})
}

// J03：父子都没了，worker 要收组，可它那份登记读不出来。读不出不等于没有：它知道自己收的是哪一组。
func TestWorkerCleansUnreadableRecord(t *testing.T) {
	orphanRuns(t, 3, func(l *lab, g entry, w s5Job) func() {
		path := l.home + "/tasks/" + l.task + "/jobs/" + w.Gen + ".json"
		l.ok(os.Chmod(path, 0))
		l.killBoth()
		return func() { l.ok(os.Chmod(path, 0o600)) }
	})
}

// 读得出、但已经换了人：worker 不许凭旧身份去收（和 TestWorkerDoesNotCleanReplacedJob 一样，这里走的是裁判没了、
// worker 断了线的那条路）。改完的程序先拿收组的依据，也不能拿它去动已经换了归属的组。
func TestWorkerDoesNotDrainReplacement(t *testing.T) {
	t.Parallel()
	for _, door := range []string{"claude", "codex"} {
		t.Run(door, func(t *testing.T) {
			t.Parallel()
			l := newLab(t, door, "none")
			l.book("check", rule{"when": "", "busy": "self", "hold": "一直不放"})
			l.open()
			for i := range 2 {
				g := l.busyGroup("job", i+1)
				w := l.runningWorker(g)
				path := l.home + "/tasks/" + l.task + "/jobs/" + w.Gen + ".json"
				was := read(path)
				var r map[string]any
				l.ok(json.Unmarshal([]byte(was), &r))
				r["key"] = "别的一次"
				b, err := json.Marshal(r)
				l.ok(err)
				l.write(path, string(b))
				l.killBoth()
				l.poll("worker 退了", func() bool { return workerGone(g, w) })
				if len(remains(g)) == 0 {
					l.fail("登记换了人，断了线的 worker 还是按旧身份把那一组收了")
				}
				clearGroup(g)
				l.write(path, was) // 还原，让下一任照常收登记
				l.must("find")
			}
			l.settled()
		})
	}
}

// 检查在跑的时候，它那份登记（或者整个任务目录）被删了：裁判收尾、worker 断线，都不能因为“登记不存在”就撤手。
// 手里的组长身份还在，照它收；三秒内那一组要空，不叫 find（第五轮中途评审 Q01）。
func TestCheckGroupCollectedWhenRecordRemoved(t *testing.T) {
	for _, what := range []string{"登记", "任务目录"} {
		t.Run(what, func(t *testing.T) {
			doors(t, func(t *testing.T, l *lab) {
				l.book("check", rule{"when": "", "hold": "查着"})
				l.open()
				l.untilLog("正查着", 1, holding("查着"))
				g := l.find1(func(e entry) bool { return e.Ev == "job" })
				w := l.runningWorker(g)
				dir := l.home + "/tasks/" + l.task
				if what == "登记" {
					l.ok(os.Remove(dir + "/jobs/" + w.Gen + ".json"))
					l.ctl("stop") // 答什么都行，要看的是那一组
				} else {
					l.poll("任务目录删掉", func() bool { return os.RemoveAll(dir) == nil }) // 裁判正往里写，一次可能删不干净；它走不走见 TestJudgeLeavesWhenTaskRemoved
				}
				l.poll("worker 走了", func() bool { return workerGone(g, w) }) // 最后一个能收的走了，那一组就该已经空了
				for end := time.Now().Add(3 * time.Second); len(remains(g)) > 0; time.Sleep(20 * time.Millisecond) {
					if time.Now().After(end) {
						l.fail("%s被删了，三秒了检查那一组 %d 还剩 %v（worker %d 在=%v）", what, g.Pgid, remains(g), w.Worker.Pid, born(w.Worker.Pid) == w.Worker.Born)
					}
				}
				if what == "登记" {
					l.settled()
				}
			})
		})
	}
}

// 裁判正看到一半，任务目录被删了。它每一眼开头才核对目录还在不在：这一眼剩下的写盘要是把目录又建出来，
// 下一眼就看不出事情已经没了，拿着断头的流水接着跑。写盘不许建任务目录，裁判要走（和 G-F09 叫醒进程那处同一个原因）。
func TestJudgeLeavesWhenTaskRemoved(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.book("check", rule{"when": "", "hold": "查着"})
		l.open()
		l.untilLog("正查着", 1, holding("查着"))
		g := l.find1(func(e entry) bool { return e.Ev == "job" })
		l.write(l.home+"/kill.json", `{"inst": "judge#1", "name": "git", "n": 1, "do": "stop"}`)
		v := l.pausedAt("judge#1", "git") // 核对过目录还在、正要看代码
		l.ok(os.Remove(l.home + "/kill.json"))
		// 父进程也先停住。它看到目录没了就退，它一退，系统会给还停着的裁判发 HUP，裁判就不是自己走的了。
		parent, _ := l.runs()
		l.ok(unix.Kill(parent, unix.SIGSTOP))
		dir := l.home + "/tasks/" + l.task
		l.ok(os.RemoveAll(dir))
		l.ok(unix.Kill(v.Pid, unix.SIGCONT))
		l.ok(unix.Kill(parent, unix.SIGCONT))
		for end := time.Now().Add(15 * time.Second); !l.noRun(); time.Sleep(50 * time.Millisecond) {
			if time.Now().After(end) {
				var back []string
				filepath.WalkDir(dir, func(path string, _ os.DirEntry, _ error) error {
					back = append(back, strings.TrimPrefix(path, dir))
					return nil
				})
				l.fail("任务目录删了十五秒，裁判还没走；目录又建出来了：%q", back)
			}
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			l.fail("裁判走了，删掉的任务目录却又在了（%v）", err)
		}
		l.poll("查着的那一组也收干净了", func() bool { return len(remains(g)) == 0 })
	})
}

// worker 起完命令以后自己另开会话。它被停住（像卡在盘上），裁判父子和组长都没了：系统不能顺手把它也收走
// （只另建进程组的话，组长一退，系统会给停住的孤儿组发 HUP，它一放开就死），它是最后一个能收那一组的。
// 放开以后它自己收，三秒内那一组要空，不叫 find（第五轮中途评审 Q08）。
func TestStoppedWorkerOutlivesLeader(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.book("check", rule{"when": "", "hold": "查着"})
		l.open()
		l.untilLog("正查着", 1, holding("查着"))
		g := l.find1(func(e entry) bool { return e.Ev == "job" })
		w := l.runningWorker(g)
		l.s5Freeze(w.Worker.Pid, w.Worker.Born) // 先停住它：裁判一没它就会去收
		l.killBoth()
		if born(w.Leader.Pid) == w.Leader.Born { // 裁判走之前可能已经去收了
			l.kill(w.Leader.Pid, w.Leader.Born)
		}
		l.ok(unix.Kill(w.Worker.Pid, unix.SIGCONT))
		for end := time.Now().Add(3 * time.Second); len(remains(g)) > 0; time.Sleep(20 * time.Millisecond) {
			if time.Now().After(end) {
				l.fail("worker 放开三秒了，那一组还剩 %v（worker 在=%v）", remains(g), !workerGone(g, w))
			}
		}
		l.must("find")
		l.settled()
	})
}
