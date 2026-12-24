package e2e

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// 原则二续：最后一个能收的人活到核空，调用者被强杀也一样。
// 只读命令的调用者被强杀，由下一任接着收；守护先没了，由在场的裁判接过来；孤儿裁判卡死了，交接有总期限。

// r5SlowGit 是会卡住的 git，还带一个自己的子进程。和 s8SlowGit 不同：收的时候只杀 git 自己，子进程会留下。
func (l *lab) r5SlowGit() (hang string) {
	l.Helper()
	hang = l.s8SlowGit()
	git, err := exec.LookPath("git")
	l.ok(err)
	l.write(l.home+"/s4-git", "#!/bin/sh\nif test -e "+hang+"; then /bin/sleep 300 & echo $! > "+hang+".kid; echo $$ > "+hang+".seen; wait; fi\nexec "+git+" \"$@\"\n")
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
	l.Cleanup(func() { // 没人收的，这里收掉自己起的这一个
		if born(pid) == at {
			unix.Kill(pid, unix.SIGKILL)
		}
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

// 先登记、再放行：登记还没写成就被强杀，那条命令一步都不许跑。杀在这一眼头一条 git 以后的头两个落点上：
// 照规矩写的，这两步是写登记，命令还等在管道上，自己退；先起了再补登记的，命令已经在跑，没人认得它。
// 登记不走落点的程序杀不到那一刻，过一会儿改由这里强杀，结果一样要收干净。
func TestQueryIsBookedBeforeItRuns(t *testing.T) {
	for n := 1; n <= 2; n++ {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			t.Parallel()
			l := newLab(t, "claude", "none")
			hang := l.r5SlowGit()
			l.r4Idle()
			_, judge := l.runs()
			jb := born(judge)
			l.s5Freeze(judge, jb) // 停住它再一起摆好：不然会有一条 git 赶在上弦以前就卡住
			l.write(hang, "")
			l.armAfter("judge", "git", n)
			l.ok(unix.Kill(judge, unix.SIGCONT))
			for end := time.Now().Add(5 * time.Second); born(judge) == jb && time.Now().Before(end); {
				time.Sleep(10 * time.Millisecond)
			}
			if born(judge) == jb {
				l.kill(judge, jb)
			}
			l.ok(os.Remove(hang))
			time.Sleep(time.Second) // 已经在跑的，够它报出自己是谁；还等在管道上的，什么都不会写
			number := func(path string) (int, int64) {
				pid, _ := strconv.Atoi(strings.TrimSpace(read(path)))
				if pid <= 0 {
					return 0, 0
				}
				return pid, born(pid)
			}
			git, gb := number(hang + ".seen")
			kid, kb := number(hang + ".kid")
			if gb != 0 || kb != 0 {
				l.Cleanup(func() { // 没人收的，这里收掉自己起的这两个
					for pid, at := range map[int]int64{git: gb, kid: kb} {
						if pid > 1 && at != 0 && born(pid) == at {
							unix.Kill(pid, unix.SIGKILL)
						}
					}
				})
				l.r5Gone("登记写成以前裁判就没了，那条命令却跑了起来", git, max(gb, 1), kid, max(kb, 1))
			}
			os.Remove(l.home + "/kill.json")
			l.settled()
		})
	}
}

// 列格子也是只读命令，一样有人收。
func TestKilledJudgeLeavesNoRexQuery(t *testing.T) {
	if host() != "rex" {
		t.Skip("没有 Rex，没跑")
	}
	t.Parallel()
	l := newLab(t, "claude", "rex")
	l.watchRex()
	l.r4Idle()
	waiting, _ := l.slowRex(`*"ls --json"*|*"block ls"*`)
	l.poll("裁判卡在列格子上", waiting)
	_, judge := l.runs()
	jb := born(judge)
	var query proc
	l.poll("找得到那条查询", func() bool {
		for _, p := range l.procs() {
			if p.Parent == judge && strings.Contains(p.Args, l.rexBin+" ") {
				query = p
			}
		}
		return query.Pid != 0
	})
	qb := born(query.Pid)
	l.kill(judge, jb)
	l.r5Gone("裁判被强杀、又起了一个，列格子的那一条", query.Pid, qb, 0, -1)
	l.settled()
}

// 登记里的号后来给了别人：出生时间对不上，不许动它。登记放在哪儿、长什么样由程序定，这里只把里面的号换成一个不相干的进程。
func TestQueryRecordOfSomeoneElseIsSpared(t *testing.T) {
	t.Parallel()
	l := newLab(t, "claude", "none")
	hang := l.r5SlowGit()
	l.r4Idle()
	git, gb := l.s8Hung(hang)
	kid, kb := l.r5Kid(hang)
	l.ok(os.Remove(hang))
	l.killBoth()
	other, ob := l.r5Stranger()
	number, changed := regexp.MustCompile(`\b`+strconv.Itoa(git)+`\b`), 0
	l.ok(filepath.WalkDir(l.taskDir(), func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() || strings.HasSuffix(path, ".jsonl") {
			return err
		}
		if b := read(path); number.MatchString(b) {
			changed++
			l.write(path, number.ReplaceAllString(b, strconv.Itoa(other)))
		}
		return nil
	}))
	if born(git) == gb { // 登记已经指到别处，这一条由这里收
		l.kill(git, gb)
	}
	if born(kid) == kb {
		l.kill(kid, kb)
	}
	if changed == 0 {
		l.unset("任务目录里找不到写着 %d 的登记", git)
	}
	l.ctl("find") // 收下、说对不上都行
	l.ctl("stop")
	if born(other) != ob {
		l.fail("登记里的号已经是别人的（%d），出生时间对不上，却把它收了", other)
	}
	l.settled()
}

// r5Stranger 是一个和飞轮不相干的进程，自己一个会话、一个组。
func (l *lab) r5Stranger() (pid int, at int64) {
	l.Helper()
	c := exec.Command("/bin/sleep", "300")
	c.SysProcAttr = &unix.SysProcAttr{Setsid: true}
	l.ok(c.Start())
	gone := make(chan struct{})
	go func() { c.Wait(); close(gone) }()
	l.Cleanup(func() { c.Process.Kill(); <-gone })
	return c.Process.Pid, born(c.Process.Pid)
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
	for end := time.Now().Add(30 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		left := l.r5Alive(git, gb, kid, kb)
		if left == "" {
			return
		}
		if time.Now().After(end) {
			l.fail("%s，三十秒了还没人收：%s", when, left)
		}
	}
}

// 守护先没了，客户端后来也没了，留下一个自己的后台程序。座位不会重开，没有别人会去收：
// 在场的裁判自己接过来，不等下一次有人进那把锁。客户端还在干活的时候，不许动它。
// 三种不会重开的局面：你按了暂停；信箱停住、等人来（这时裁判不敲门，也不看那一格）；有文件读不明、停着等人来。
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
		"读不明停着": {func(l *lab) {
			l.write(l.tree+"/.fw/cases.json", "{")
			l.until("停在读不明上", func(s status) bool { return s.NeedsYou && slices.Contains(s.Held, "read") })
		}, func(l *lab) {
			l.ok(os.Remove(l.tree + "/.fw/cases.json"))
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
				for end := time.Now().Add(30 * time.Second); born(kid.Pid) == kid.Born; time.Sleep(50 * time.Millisecond) {
					if time.Now().After(end) {
						l.fail("守护、客户端都没了，它留下的 %d 过了三十秒还没人收", kid.Pid)
					}
				}
				c.back(l)
				l.merge(expect{})
			})
		})
	}
}

// r5Orphan 摆一个收尾时卡死的孤儿裁判：旁听的那一头照样答得出“在收尾”。phase 是它最后停在哪一步。
func (l *lab) r5Orphan(orphan int) (judge int, jb int64, phase string) {
	l.Helper()
	l.r5StuckLeaving()
	l.spec["ms"].(map[string]int)["orphan"] = orphan
	l.r4Idle()
	parent, judge := l.runs()
	jb = born(judge)
	l.write(l.home+"/stuck-close", "")
	l.Cleanup(func() { os.Remove(l.home + "/stuck-close") })
	l.kill(parent, born(parent))
	l.poll("裁判卡在收尾里", func() bool { return read(l.home+"/stuck-close.seen") != "" })
	var r struct{ Phase string }
	l.ok(json.Unmarshal([]byte(read(l.taskDir()+"/judge.json")), &r))
	if born(judge) != jb || r.Phase == "" {
		l.unset("裁判 %d 该卡在收尾里，它的登记：%+v", judge, r)
	}
	return judge, jb, r.Phase
}

// 父的没了，裁判收尾时卡死在一件不会返回的事上，旁听的那一头照样答得出“在收尾”。答得出不能一直续期：
// 从认出它是孤儿算起，满了 ms.orphan 就按代号收掉它、接过来，流水里说得出收的是哪一个、它停在哪儿。
// 找回、停止、钩子叫醒是同一份交接，一样要接得过来。
func TestStuckOrphanIsReplaced(t *testing.T) {
	for _, how := range []string{"find", "stop", "叫醒"} {
		t.Run(how, func(t *testing.T) {
			r4Doors(t, "none", func(t *testing.T, l *lab) {
				judge, jb, phase := l.r5Orphan(4000)
				before := len(read(l.taskDir() + "/events.jsonl"))
				start := time.Now()
				var code int
				var out string
				switch how {
				case "find":
					code, out = l.ctl("find")
				case "stop": // 停止自己的期限可能先到：说没停成，再按一次
					for code = -1; code != 0 && time.Since(start) < 60*time.Second; {
						code, out = l.ctl("stop")
					}
				case "叫醒":
					l.say(rule{"text": "在吗"})
					l.poll("叫醒以后接过来了", func() bool { p, j := l.runs(); return p != 0 && j != 0 && j != judge })
				}
				took := time.Since(start)
				if born(judge) == jb {
					l.fail("旧裁判 %d 卡死在收尾里，等了 %s 还没被收：%d %s", judge, took, code, out)
				}
				if took < 3*time.Second {
					l.fail("才 %s 就收了，没等满它的期限", took)
				}
				if took > 60*time.Second {
					l.fail("期限是 4 秒，%s 才接过来", took)
				}
				if p, j := l.runs(); code != 0 || how != "stop" && (p == 0 || j == 0) {
					l.fail("收掉以后没有接上：%d %s，父 %d、裁判 %d", code, out, p, j)
				}
				noted := func() bool {
					for line := range strings.Lines(read(l.taskDir() + "/events.jsonl")[before:]) {
						if strings.Contains(line, strconv.Itoa(judge)) && (strings.Contains(line, phase) || strings.Contains(line, "收尾")) {
							return true
						}
					}
					return false
				}
				l.poll("流水里记着收的是哪一个（"+strconv.Itoa(judge)+"）、停在哪一步（"+phase+"）", noted)
				os.Remove(l.home + "/stuck-close")
				l.settled()
			})
		})
	}
}

// 到了期限，收它以前要核对四样：父进程真没了、进程号加出生时间、父代号、子代号，都和登记对得上。
// 哪一样对不上、查不清，都不动手：旧裁判留着，号被别人用了的更不许碰，照实说没接成。
func TestOrphanIsSparedWhenAnythingDisagrees(t *testing.T) {
	type record = map[string]any
	for what, spoil := range map[string]func(run, judge record, pid int, at int64){
		"出生时间对不上": func(run, judge record, pid int, at int64) { judge["born"] = at - 1 },
		"号已经是别人的": func(run, judge record, pid int, at int64) { judge["pid"] = pid },
		"父代号对不上":  func(run, judge record, pid int, at int64) { judge["RunGen"] = "别的一代" },
		"子代号对不上":  func(run, judge record, pid int, at int64) { judge["Gen"] = "别的一代" },
		"父进程还活着": func(run, judge record, pid int, at int64) {
			run["pid"], run["born"] = pid, at
			parent := judge["Parent"].(record)
			parent["pid"], parent["born"] = pid, at
		},
		"登记读不明": nil,
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			l := newLab(t, "claude", "none")
			// 登记改过以后问不到“在收尾”，交接只等一个 ms.run：它要比孤儿期限长，不然期限没到人就走了，什么都没验到
			l.spec["ms"].(map[string]int)["run"] = 5000
			l.spec["ms"].(map[string]int)["wake"] = 15000
			judge, jb, _ := l.r5Orphan(1500)
			pid, at := l.r5Stranger()
			paths := []string{l.taskDir() + "/run.json", l.taskDir() + "/judge.json"}
			texts, all := []string{read(paths[0]), read(paths[1])}, []record{{}, {}}
			for i := range paths {
				d := json.NewDecoder(strings.NewReader(texts[i]))
				d.UseNumber() // 出生时间是纳秒，当成小数会丢掉尾巴
				l.ok(d.Decode(&all[i]))
			}
			if all[0]["Gen"] != all[1]["RunGen"] || all[0]["JudgeGen"] != all[1]["Gen"] || fmt.Sprint(all[1]["pid"]) != strconv.Itoa(judge) {
				l.unset("改之前两份登记该对得上：%v %v", all[0], all[1])
			}
			swap := func(path, text string) { l.write(path+".new", text); l.ok(os.Rename(path+".new", path)) }
			if spoil == nil {
				swap(paths[1], texts[1][:len(texts[1])/2])
			} else {
				spoil(all[0], all[1], pid, at)
				for i := range paths {
					b, err := json.Marshal(all[i])
					l.ok(err)
					swap(paths[i], string(b))
				}
			}
			start := time.Now()
			code, out := l.ctl("find")
			for time.Since(start) < 10*time.Second { // 期限是一秒半，给它好几倍的机会动手
				time.Sleep(50 * time.Millisecond)
			}
			if born(judge) != jb {
				l.fail("%s，却把旧裁判 %d 收了：%d %s", what, judge, code, out)
			}
			if born(pid) != at {
				l.fail("%s，却把不相干的 %d 收了：%d %s", what, pid, code, out)
			}
			if code == 0 || strings.TrimSpace(out) == "" {
				l.fail("旧裁判还占着现场，找回该说没接成、为什么：%d %q", code, out)
			}
			for i := range paths {
				swap(paths[i], texts[i])
			}
			l.ok(os.Remove(l.home + "/stuck-close"))
			l.poll("旧裁判自己放手", func() bool { return born(judge) != jb })
			l.settled()
		})
	}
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
		"	defer func() { status.Leaving(); if _, e := os.Stat(task.Home + \"/stuck-close\"); e == nil { os.WriteFile(task.Home + \"/stuck-close.seen\", []byte(\"x\"), 0600) }; for { if _, e := os.Stat(task.Home + \"/stuck-close\"); e != nil { break }; time.Sleep(50 * time.Millisecond) } }()\n"))
}
