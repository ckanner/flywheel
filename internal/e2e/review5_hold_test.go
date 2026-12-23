package e2e

import (
	"encoding/json"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// 原则二续：最后一个能收的人活到核空，调用者被强杀也一样。
// 只读命令的调用者被强杀，由下一任接着收；守护先没了，由在场的裁判接过来；孤儿裁判卡死了，交接有总期限。

// r5SlowGit 是会卡住的 git，还带一个自己的子进程。和 s8SlowGit 不同：收的时候只杀 git 自己，子进程会留下。
func (l *lab) r5SlowGit() (hang string) {
	l.Helper()
	hang = l.s8SlowGit()
	git, err := exec.LookPath("git")
	l.ok(err)
	l.write(l.home+"/s4-git", "#!/bin/sh\nif test -e "+hang+"; then /bin/sleep 60 & echo $! > "+hang+".kid; echo $$ > "+hang+".seen; wait; fi\nexec "+git+" \"$@\"\n")
	l.ok(os.Chmod(l.home+"/s4-git", 0o700))
	return hang
}

func (l *lab) r5Kid(hang string) (pid int, at int64) {
	l.Helper()
	l.poll("git 的子进程也起来了", func() bool {
		pid, _ = strconv.Atoi(strings.TrimSpace(read(hang + ".kid")))
		at = born(pid)
		return pid > 0 && at != 0
	})
	return pid, at
}

// 裁判正等着 git 就被强杀：git 和它的子进程没有人等了。父进程重起裁判，新的那一任要认得它们、收掉，
// 别的命令照常跑。只看父子都在的时候；谁也不来的，照文档写明的，由它自己退。
func TestKilledJudgeLeavesNoQuery(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		hang := l.r5SlowGit()
		l.r4Idle()
		git, gb := l.s8Hung(hang)
		kid, kb := l.r5Kid(hang)
		_, judge := l.runs()
		l.ok(os.Remove(hang)) // 新的裁判要用 git，不能又卡住
		l.kill(judge, born(judge))
		l.r5Gone("裁判被强杀、又起了一个", git, gb, kid, kb)
		l.settled()
	})
}

// 父子一起被强杀，过后按找回、按停止：都要先收掉上一任没收的。
func TestKilledPairLeavesNoQuery(t *testing.T) {
	for _, how := range []string{"find", "stop"} {
		t.Run(how, func(t *testing.T) {
			r4Doors(t, "none", func(t *testing.T, l *lab) {
				hang := l.r5SlowGit()
				l.r4Idle()
				git, gb := l.s8Hung(hang)
				kid, kb := l.r5Kid(hang)
				l.ok(os.Remove(hang))
				l.killBoth()
				l.must(how)
				if left := l.r5Alive(git, gb, kid, kb); left != "" {
					l.fail("按 %s 答成了，上一任起的还在：%s", how, left)
				}
				if how == "find" {
					l.settled()
				}
			})
		})
	}
}

func (l *lab) r5Alive(git int, gb int64, kid int, kb int64) (left string) {
	if born(git) == gb {
		left += " git " + strconv.Itoa(git)
	}
	if born(kid) == kb {
		left += " 它的子进程 " + strconv.Itoa(kid)
	}
	return left
}

func (l *lab) r5Gone(when string, git int, gb int64, kid int, kb int64) {
	l.Helper()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		left := l.r5Alive(git, gb, kid, kb)
		if left == "" {
			return
		}
		if time.Now().After(end) {
			l.fail("%s，十秒了还没人收：%s", when, left)
		}
	}
}

// 守护先没了，客户端后来也没了，留下一个自己的后台程序。座位不会重开，没有别人会去收：
// 在场的裁判自己接过来，不等下一次有人进那把锁。客户端还在干活的时候，不许动它。
// 两种不会重开的局面：你按了暂停；信箱停住、等人来（这时裁判不敲门，也不看那一格）。
func TestJudgeTakesOverFromDeadGuard(t *testing.T) {
	for what, c := range map[string]struct{ stop, back func(l *lab) }{
		"暂停着": {func(l *lab) { l.must("pause") }, func(l *lab) { l.must("resume") }},
		"信箱停着等人": {func(l *lab) {
			l.write(l.dir+"/原来的登记", read(l.mail()+"mailbox.json"))
			l.write(l.dir+"/半份登记", `"17979`)
			l.ok(os.Rename(l.dir+"/半份登记", l.mail()+"mailbox.json"))
			l.until("停在信箱上", func(s status) bool { return s.NeedsYou && slices.Contains(s.Held, "mailbox") })
		}, func(l *lab) {
			l.ok(os.Rename(l.dir+"/原来的登记", l.mail()+"mailbox.json"))
			l.must("resume")
		}},
	} {
		t.Run(what, func(t *testing.T) {
			r4Doors(t, "none", func(t *testing.T, l *lab) {
				l.book("turn", rule{"when": "start 1", "code": "甲", "spawn": true}, rule{"when": "fix 意见1", "code": "乙"})
				l.book("review", rule{"when": "甲|", "open": []string{"意见1"}})
				l.open()
				l.untilWait("deliver")
				client := l.find1(func(e entry) bool { return e.Ev == "open" && e.Pid == l.clientPid() })
				kid := l.find1(ev("child"))
				var guard struct {
					PID  int
					Born int64
				}
				l.ok(json.Unmarshal([]byte(read(l.taskDir()+"/dev-guard.json")), &guard))
				c.stop(l)
				l.kill(guard.PID, guard.Born)
				time.Sleep(1500 * time.Millisecond) // 裁判每 50 毫秒看一眼：够它看好多眼
				if born(client.Pid) != client.Born || born(kid.Pid) != kid.Born {
					l.fail("只是守护没了，裁判把还在用的客户端或它的后台程序收了")
				}
				l.kill(client.Pid, client.Born)
				for end := time.Now().Add(8 * time.Second); born(kid.Pid) == kid.Born; time.Sleep(50 * time.Millisecond) {
					if time.Now().After(end) {
						l.fail("守护、客户端都没了，它留下的 %d 过了八秒还没人收", kid.Pid)
					}
				}
				c.back(l)
				l.merge(expect{})
			})
		})
	}
}

// 父的没了，裁判收尾时卡死在一件不会返回的事上，旁听的那一头照样答得出“在收尾”。答得出不能一直续期：
// 从认出它是孤儿算起，满了 ms.orphan 就按代号收掉它、接过来，说得出收的是哪一个、它停在哪儿。
func TestStuckOrphanIsReplaced(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.r5StuckLeaving()
		l.spec["ms"].(map[string]int)["orphan"] = 4000
		l.r4Idle()
		parent, judge := l.runs()
		jb := born(judge)
		l.write(l.home+"/stuck-close", "")
		l.kill(parent, born(parent))
		start := time.Now()
		code, out := l.ctl("find")
		took := time.Since(start)
		if born(judge) == jb {
			l.fail("旧裁判 %d 卡死在收尾里，等了 %s 还没被收：%d %s", judge, took, code, out)
		}
		if took < 3*time.Second {
			l.fail("才 %s 就收了，没等满它的期限", took)
		}
		if took > 20*time.Second {
			l.fail("期限是 4 秒，%s 才接过来", took)
		}
		if p, j := l.runs(); code != 0 || p == 0 || j == 0 {
			l.fail("收掉以后没有接上：%d %s，父 %d、裁判 %d", code, out, p, j)
		}
		said := out + read(l.taskDir()+"/run.out") + read(l.taskDir()+"/events.jsonl")
		if !strings.Contains(said, strconv.Itoa(judge)) {
			l.fail("没留下收的是哪一个（%d）：%s", judge, out)
		}
		l.ok(os.Remove(l.home + "/stuck-close"))
		l.settled()
	})
}

// 只是收尾慢、没到期限的，不许抢：等它自己放手。
func TestSlowOrphanIsWaitedFor(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.r5StuckLeaving()
		l.spec["ms"].(map[string]int)["orphan"] = 15000
		l.r4Idle()
		parent, judge := l.runs()
		jb := born(judge)
		l.write(l.home+"/stuck-close", "")
		l.kill(parent, born(parent))
		let := make(chan time.Time, 1)
		time.AfterFunc(6*time.Second, func() { let <- time.Now(); os.Remove(l.home + "/stuck-close") })
		l.must("find")
		done := time.Now()
		select {
		case at := <-let:
			if done.Before(at) {
				l.fail("它还在收尾，就接过来了")
			}
		default:
			l.fail("它还在收尾、期限也没到，find 就说好了")
		}
		if born(judge) == jb {
			l.fail("旧裁判还在，新的就起来了")
		}
		l.settled()
	})
}

func (l *lab) r5StuckLeaving() {
	l.Helper()
	l.r4Use(r4OverlayFw(l.T, "r5-stuck-close", "../../cmd/fw/judge.go", "	defer status.Leaving()\n",
		"	defer func() { status.Leaving(); for { if _, e := os.Stat(task.Home + \"/stuck-close\"); e != nil { break }; time.Sleep(50 * time.Millisecond) } }()\n"))
}
