package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
)

// 系统一时读不了一个文件（盘卡了一下、权限闪了一下），不是结论：过一秒再看，三眼都读不了才停下，停的时候说是哪个文件。
// 约定见 docs/files.md“系统读不了”。
//
// 现场不靠掐时间改权限：测试版在每次打开、列目录、看一眼文件之前问一句 task.Reading（internal/task/fault.go），
// 按 unreadable.json 说的让某种进程的某一眼读不了，每一眼都记进 unreadable.log。

// blind 是一条“这一眼读不了”，字段的意思见 internal/task/fault.go。
type blind struct {
	Role, File, In string
	Skip, Times    int
}

// blindFw 是会听 unreadable.json 的那一版程序。产品代码里没有这几句，编的时候才加进去。
func blindFw(t *testing.T) string {
	t.Helper()
	const dir, proc = "../task/dir.go", "../proc/proc.go"
	at := func(file, head, fail string) edit {
		return edit{file, head, head + " if err := Reading(path); err != nil { " + fail + " };"}
	}
	return overlayFw(t, "blind", []edit{
		at(dir, "func OpenFile(path string, flags int, mode os.FileMode) (*os.File, error) {", "return nil, err"),
		at(dir, "func Stat(path string) (os.FileInfo, error) {", "return nil, err"),
		at(dir, "func Lstat(path string) (os.FileInfo, error) {", "return nil, err"),
		at(dir, "func ReadDir(path string) ([]os.DirEntry, error) {", "return nil, err"),
		{"../proc/mailbox.go", "info, err := os.Lstat(m.Path)", "info, err := os.Lstat(m.Path); if e := task.Reading(m.Path); e != nil { err = e }"},
		{proc, `k, e := unix.SysctlKinfoProc("kern.proc.pid", pid)`, `k, e := unix.SysctlKinfoProc("kern.proc.pid", pid); if task.Reading("/进程/"+task.Num(pid)) != nil { e = unix.ENOMEM }`},
		{proc, `group, err := unix.SysctlKinfoProcSlice("kern.proc.pgrp", r.PID)`, `group, err := unix.SysctlKinfoProcSlice("kern.proc.pgrp", r.PID); if task.Reading("/进程组/"+task.Num(r.PID)) != nil { err = unix.ENOMEM }`},
		{proc, "id, err := getsid(pid)", `id, err := getsid(pid); if task.Reading("/会话/"+task.Num(pid)) != nil { err = unix.ENOMEM }`},
	})
}

func (l *lab) blind(rules ...blind) {
	l.Helper()
	b, err := json.Marshal(rules)
	l.ok(err)
	l.write(l.home+"/unreadable.json", string(b))
}

// blinked 是读不了的那几眼：谁、什么时候（毫秒）、哪个文件。
func (l *lab) blinked() (all []blink) {
	for line := range strings.Lines(read(l.home + "/unreadable.log")) {
		var b blink
		var n int
		var bad bool
		if k, _ := fmt.Sscan(line, &n, &bad, &b.pid, &b.role, &b.at, &b.path); k == 6 && bad {
			all = append(all, b)
		}
	}
	return
}

type blink struct {
	pid  int
	role string
	at   int64
	path string
}

// looks 把同一个进程挨着的几次读并成一眼：隔不到 0.9 秒的算同一眼。
func looks(all []blink) (n int) {
	last := map[int]int64{}
	for _, b := range all {
		if b.at-last[b.pid] >= 900 {
			n++
			last[b.pid] = b.at
		}
	}
	return n
}

// rough 是一路上记下的波折：崩过、停下过、早退过、敲门没送到、检查没给出结果。
func (l *lab) rough() (wrong []string) {
	l.Helper()
	if f := l.s3Failure(); f.At != 0 {
		wrong = append(wrong, "算了一次故障："+read(l.taskDir()+"/failure.json"))
	}
	for line := range strings.Lines(read(l.taskDir() + "/events.jsonl")) {
		if regexp.MustCompile(`"kind":"(cleanup|unreadable|missing|mailbox|hook\.closed|early\.exit)"|"Problem":|"Lost":true`).MatchString(line) {
			wrong = append(wrong, "记了一笔："+strings.TrimSpace(line))
		}
	}
	return
}

// quiet 看这件事从头到尾是不是一点波折都没有：没崩过、没停下过、没重开客户端、没白跑检查。
func (l *lab) quiet() (wrong []string) {
	l.Helper()
	wrong = l.rough()
	bad := func(format string, args ...any) { wrong = append(wrong, fmt.Sprintf(format, args...)) }
	if n := l.count(ev("open")); n != 1 {
		bad("客户端开了 %d 个", n)
	}
	if n := l.s5Events("launch"); n != 1 {
		bad("座位起了 %d 回", n)
	}
	for _, kind := range []string{"check", "review"} {
		if n := l.count(func(e entry) bool { return e.Ev == "job" && e.Kind == kind }); n != 1 {
			bad("%s 跑了 %d 次", kind, n)
		}
	}
	return
}

// TestOneUnreadableLookIsNoVerdict：一眼读不了，下一眼就好了。事情照样从头做到交付，中间什么都没发生过。
func TestOneUnreadableLookIsNoVerdict(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		rule blind
		door string
	}{
		{"没有读不了的（对照）", blind{File: "^$"}, "claude"},
		// 裁判：扫座位、扫检查、等旧组
		{"A1 扫座位前核对原件", blind{"judge", `/tasks/T1$`, `sweepRole proc\.CheckOriginal`, 0, 1}, "claude"},
		{"A2 列座位登记", blind{"judge", `/seats$`, `sweepRole`, 0, 1}, "claude"},
		{"A3 扫座位时打开座位锁", blind{"judge", `/dev\.lock$`, `sweepRole`, 0, 1}, "claude"},
		{"A3 开座位时打开座位锁", blind{"judge", `/dev\.lock$`, `replaceSeat`, 0, 1}, "claude"},
		{"A4 守护登记", blind{"judge", `/dev-guard\.json$`, `GroupFree`, 0, 1}, "claude"},
		{"A5 裁判起来先核对原件", blind{"judge", `/tasks/T1$`, `proc\.Sweep proc\.CheckOriginal`, 0, 1}, "claude"},
		{"A6 扫检查前核对原件", blind{"judge", `/tasks/T1$`, `StopJobs proc\.CheckOriginal`, 0, 1}, "claude"},
		{"A6 列检查登记", blind{"judge", `/jobs$`, `StopJobs`, 0, 1}, "claude"},
		{"A8 父进程读故障记录", blind{"run", `/failure\.json$`, `proc\.supervise`, 0, 1}, "claude"},
		// 读不了一次就崩、就退、就算一次失败的
		{"B9 列收件夹", blind{"judge", `/in$`, `main\.judge `, 5, 1}, "claude"},
		{"B10 裁判起来列收件夹", blind{"judge", `/in$`, `main\.main task\.Files`, 0, 1}, "claude"},
		{"B10 裁判起来读父进程登记", blind{"judge", `/run\.json$`, `main\.main proc\.Registration`, 0, 1}, "claude"},
		{"B10 裁判起来读规格", blind{"judge", `/spec\.json$`, `LoadSpec`, 0, 1}, "claude"},
		{"B10 裁判起来读 host.json", blind{"judge", `/host\.json$`, `host\.Load`, 0, 1}, "claude"},
		{"B10 裁判起来读流水", blind{"judge", `/events\.jsonl$`, `main\.replay`, 0, 1}, "claude"},
		{"B11 检查的结果", blind{"judge", `/result\.json$`, ``, 0, 1}, "claude"},
		{"B12 组长核对登记", blind{"job", `/jobs/[^/]+\.json$`, `proc\.Job proc\.JobRecord\.current`, 0, 1}, "claude"},
		{"B12 组长起命令前再核对", blind{"job", `/jobs/[^/]+\.json$`, `proc\.Job proc\.JobRecord\.current`, 1, 1}, "claude"},
		{"B12 worker 核对登记", blind{"job", `/jobs/[^/]+\.json$`, `runCommand`, 0, 1}, "claude"},
		{"B12 worker 收尾核对登记", blind{"job", `/jobs/[^/]+\.json$`, `finishCommand`, 0, 1}, "claude"},
		{"B12 看裁判还在不在", blind{"job", `/judge\.json$`, ``, 0, 1}, "claude"},
		{"B12 worker 核对编号", blind{"job", `/mailbox\.json$`, `runCommand task\.CheckInstance`, 0, 1}, "claude"},
		{"B12 裁判取检查的登记", blind{"judge", `/jobs/[^/]+\.json$`, `proc\.JobRecord\.current`, 0, 1}, "claude"},
		{"B12 裁判收检查的登记", blind{"judge", `/jobs/[^/]+\.json$`, `cleanJob`, 0, 1}, "claude"},
		{"B14 钩子核对原件", blind{"hook", `/tasks/T1$`, `CheckOriginal`, 0, 1}, "claude"},
		{"B14 钩子读编号", blind{"hook", `/mailbox\.json$`, `BindInstance`, 0, 1}, "claude"},
		{"B14 钩子读 host.json", blind{"hook", `/host\.json$`, `BindInstance`, 0, 1}, "claude"},
		{"B14 钩子读规格", blind{"hook", `/spec\.json$`, `LoadSpec`, 0, 1}, "claude"},
		{"B14 座位核对原件", blind{"seat", `/tasks/T1$`, `CheckOriginal`, 0, 1}, "claude"},
		{"B14 座位读编号", blind{"seat", `/mailbox\.json$`, `BindInstance`, 0, 1}, "claude"},
		{"B14 座位读 host.json", blind{"seat", `/host\.json$`, `BindInstance`, 0, 1}, "claude"},
		{"B14 座位读规格", blind{"seat", `/spec\.json$`, `LoadSpec`, 0, 1}, "claude"},
		{"B14 父进程核对原件", blind{"run", `/tasks/T1$`, `main\.main proc\.CheckOriginal`, 0, 1}, "claude"},
		{"B14 父进程读编号", blind{"run", `/mailbox\.json$`, `BindInstance`, 0, 1}, "claude"},
		{"B14 父进程读 host.json", blind{"run", `/host\.json$`, `BindInstance`, 0, 1}, "claude"},
		{"B14 检查核对原件", blind{"job", `/tasks/T1$`, `main\.main proc\.CheckOriginal`, 0, 1}, "claude"},
		{"B14 检查读编号", blind{"job", `/mailbox\.json$`, `BindInstance`, 0, 1}, "claude"},
		{"B14 检查读 host.json", blind{"job", `/host\.json$`, `BindInstance`, 0, 1}, "claude"},
		{"B15 钩子读座位登记", blind{"hook", `/seats/dev-1\.json$`, `main\.main hook\.Hook proc\.ClientAt`, 0, 1}, "claude"},
		{"B15 座位等旧组", blind{"seat", `/dev-guard\.json$`, `GroupFree`, 0, 1}, "claude"},
		{"B15 座位用信箱", blind{"seat", `/mail/mailbox\.json$`, `UseMail`, 0, 1}, "claude"},
		{"B15 守护认座位", blind{"guard", `/mail/dev\.json$`, `proc\.Guard`, 0, 1}, "claude"},
		{"B15 守护记已经起稳", blind{"guard", `/seats/dev-1\.json$`, `proc\.Guard`, 0, 1}, "claude"},
		{"B16 裁判问进程在不在", blind{"judge", `^/进程/`, `main\.\(\*runner\)`, 5, 1}, "claude"},
		{"B16 裁判列一组", blind{"judge", `^/进程组/`, ``, 0, 1}, "claude"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			l := newLab(t, c.door, "none")
			l.r4Use(blindFw(t))
			l.blind(c.rule)
			guard := strings.Contains(c.name, "起稳")
			if guard { // 要活过三秒才记“已经起稳”
				l.book("turn", rule{"when": "start 1", "code": "甲", "hold": "站着"})
			}
			l.open()
			if guard {
				l.poll("记了已经起稳", func() bool { return l.s5Events("healthy") == 1 })
				l.release("站着")
			}
			l.merge(expect{})
			if n := len(l.blinked()); n != c.rule.Times {
				l.fail("没摆成：该有 %d 眼读不了，实际 %d 眼：%v", c.rule.Times, n, l.blinked())
			}
			if wrong := l.quiet(); len(wrong) > 0 {
				l.fail("只是一眼读不了，却：\n  %s", strings.Join(wrong, "\n  "))
			}
		})
	}
}

// TestThreeUnreadableLooksStop：一直读不了，隔一秒看一眼，第三眼才算数。裁判看的，停下等人，现状说得出是哪个文件；
// 裁判、父进程自己起不来的，记成一次故障，也说得出是哪个文件。好了以后按继续（自己会重来的不用按），照样做到交付。
func TestThreeUnreadableLooksStop(t *testing.T) {
	t.Parallel()
	const held, crash = "停下等人", "记一次故障"
	for _, c := range []struct {
		name, how, says string
		rule            blind
	}{
		{"A1 扫座位前核对原件", held, "/tasks/T1", blind{"judge", `/tasks/T1$`, `sweepRole proc\.CheckOriginal`, 0, 0}},
		{"A2 列座位登记", held, "/seats", blind{"judge", `/seats$`, `sweepRole`, 0, 0}},
		{"A3 打开座位锁", held, "/dev.lock", blind{"judge", `/dev\.lock$`, ``, 0, 0}},
		{"A4 守护登记", held, "/dev-guard.json", blind{"judge", `/dev-guard\.json$`, `GroupFree`, 0, 0}},
		{"A5 裁判起来先核对原件", held, "/tasks/T1", blind{"judge", `/tasks/T1$`, `proc\.Sweep proc\.CheckOriginal`, 0, 0}},
		{"A6 列检查登记", held, "/jobs", blind{"judge", `/jobs$`, `StopJobs`, 0, 0}},
		{"A8 父进程读故障记录", held, "/failure.json", blind{"run", `/failure\.json$`, `proc\.supervise`, 0, 0}},
		{"B9 列收件夹", crash, "/in", blind{"judge", `/in$`, `main\.judge `, 5, 0}},
		{"B10 裁判起来读规格", crash, "/spec.json", blind{"judge", `/spec\.json$`, `LoadSpec`, 0, 0}},
		{"B10 裁判起来读流水", crash, "/events.jsonl", blind{"judge", `/events\.jsonl$`, `main\.replay`, 0, 0}},
		{"B11 检查的结果", held, "/result.json", blind{"judge", `/result\.json$`, ``, 0, 0}},
		{"B16 裁判列一组", held, "", blind{"judge", `^/进程组/`, ``, 0, 0}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			l := newLab(t, "claude", "none")
			l.r4Use(blindFw(t))
			l.blind(c.rule)
			l.writeSpec(l.dir + "/spec.json")
			code, said := l.ctl("open", l.dir+"/spec.json") // 有的一起来就停下，open 答什么看下面那两句
			var all []blink
			if c.how == held {
				l.poll("停下等人（open 退出 "+fmt.Sprint(code)+"："+said+"）", func() bool {
					all = l.blinked()
					s, ok := l.tryState()
					return ok && s.NeedsYou || l.s3Failure().Held
				})
				if _, out := l.ctl("state"); !strings.Contains(out, c.says) {
					l.fail("停下了，没说是哪个文件（%s）：%s", c.says, out)
				}
			} else {
				l.poll("记成一次故障（open 退出 "+fmt.Sprint(code)+"："+said+"）", func() bool {
					all = l.blinked()
					return l.s3Failure().At != 0
				})
				if why := read(l.taskDir() + "/failure.json"); !strings.Contains(why, c.says) {
					l.fail("记成了故障，没说是哪个文件（%s）：%s", c.says, why)
				}
			}
			if n := looks(all); n != 3 {
				l.fail("该看三眼、每眼隔一秒，实际 %d 眼：%v", n, all)
			}
			if n := l.s5Events("cleanup"); n != 0 {
				l.fail("只是读不了，却记成没收完")
			}
			l.blind()
			if c.how == held {
				l.must("resume")
			}
			l.merge(expect{})
		})
	}
}

// TestHookLooksThreeTimes：钩子没有下一轮，就在原地再看，三眼都读不了才退，不超过它自己的期限（这里 5 秒）；
// 消息虽然没送到，座位、检查都不受牵连。
func TestHookLooksThreeTimes(t *testing.T) {
	t.Parallel()
	l := newLab(t, "claude", "none")
	l.r4Use(blindFw(t))
	l.blind(blind{"hook", `/seats/dev-1\.json$`, `main\.main hook\.Hook proc\.ClientAt`, 0, 0})
	l.writeSpec(l.dir + "/spec.json")
	l.ctl("open", l.dir+"/spec.json")
	var one []blink
	l.poll("有一个钩子看完了三眼", func() bool {
		each := map[int][]blink{}
		for _, b := range l.blinked() {
			each[b.pid] = append(each[b.pid], b)
		}
		for pid, all := range each {
			if born(pid) == 0 {
				one = all
				return true
			}
		}
		return false
	})
	if n := looks(one); n != 3 {
		l.fail("钩子该看三眼、每眼隔一秒，实际 %d 眼：%v", n, one)
	}
	if took := one[len(one)-1].at - one[0].at; took > 5000 {
		l.fail("钩子看了 %d 毫秒，超过它自己的期限", took)
	}
	l.settled()
}

// TestStopLooksAgain：按停止的时候，收检查、收座位要看的东西一眼读不了，也收得掉、答得成；
// 一直读不了，在 8 秒里最多看三眼，照旧说清剩了什么、是哪个文件，好了再按一次就停妥。
func TestStopLooksAgain(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, says string
		rule       blind
	}{
		{"核对原件", "/tasks/T1", blind{"judge", `/tasks/T1$`, `StopJobs proc\.CheckOriginal`, 1, 1}},
		{"列检查登记", "/jobs", blind{"judge", `/jobs$`, `StopJobs`, 1, 1}},
		{"检查的登记", "/jobs/", blind{"judge", `/jobs/[^/]+\.json$`, `cleanJob`, 0, 1}},
		{"列座位登记", "/seats", blind{"judge", `/seats$`, `sweepRoles? .*sweepRole`, 0, 1}},
	} {
		for _, always := range []bool{false, true} {
			t.Run(c.name+map[bool]string{false: "，一眼", true: "，一直"}[always], func(t *testing.T) {
				t.Parallel()
				l := newLab(t, "claude", "none")
				l.r4Use(blindFw(t))
				l.book("check", rule{"when": "", "hold": "查着"})
				l.open()
				l.untilLog("在查", 1, holding("查着"))
				r := c.rule
				r.Skip = 0 // 开的时候那几眼已经过去了，从按停止算起
				if always {
					r.Times = 0
				}
				l.blind(r)
				code, out := l.ctl("stop")
				if len(l.blinked()) == 0 {
					l.fail("没摆成：一眼都没有读不了（停止退出 %d）：%s", code, out)
				}
				if always {
					if code == 0 || !strings.Contains(out, c.says) {
						l.fail("一直读不了，停止该退出非 0、说清是哪个文件（%s），退出的是 %d：%s", c.says, code, out)
					}
					if n := looks(l.blinked()); n > 3 {
						l.fail("一直读不了，看了 %d 眼", n)
					}
					l.blind()
					code, out = l.ctl("stop")
				}
				if code != 0 || !l.stopDone() {
					l.fail("该停妥，退出 %d：%s", code, out)
				}
				l.settled()
			})
		}
	}
}

// TestFindAnswersAfterOneUnreadableLook：连着故障、停住等人的时候按找回，父进程那一眼读不了 failure.json，
// 不能就答“无法重试”：再看一眼，照样重来。
func TestFindAnswersAfterOneUnreadableLook(t *testing.T) {
	t.Parallel()
	l := newLab(t, "claude", "none")
	l.r4Use(blindFw(t))
	l.r4Idle()
	l.s3CrashHeld()
	l.blind(blind{"run", `/failure\.json$`, `requests`, 0, 1})
	if code, out := l.ctl("find"); code != 0 {
		l.fail("一眼读不了，找回就退出 %d：%s", code, out)
	}
	if n := len(l.blinked()); n != 1 {
		l.fail("没摆成：该有一眼读不了，实际 %d 眼", n)
	}
	l.merge(expect{})
}

// TestFrozenCopyLooksAgain（A7）：起检查前铺一份代码副本，git 有一回说读不了（退出 128），下一眼就好了：不停下等人，检查只跑一次。
func TestFrozenCopyLooksAgain(t *testing.T) {
	t.Parallel()
	l := newLab(t, "claude", "none")
	once := l.s8SlowGit() + ".once"
	fail := `case "$*" in *checkout-index*) if ! test -e ` + once + `; then : > ` + once + `; echo "fatal: unable to read" >&2; exit 128; fi;; esac` + "\n"
	l.ok(os.WriteFile(l.home+"/s4-git", []byte(strings.Replace(read(l.home+"/s4-git"), "\n", "\n"+fail, 1)), 0o700))
	l.open()
	l.merge(expect{})
	if _, err := os.Stat(once); err != nil {
		l.fail("没摆成：铺副本的那条 git 没有失败过")
	}
	if wrong := l.quiet(); len(wrong) > 0 {
		l.fail("只是一眼读不了，却：\n  %s", strings.Join(wrong, "\n  "))
	}
}

// TestQueuedKnockLooksAgain（B12）：codex 闲着，检查退回了一件事，裁判排队去敲门。排队的那条命令有一眼读不了信箱：
// 再看一眼就敲到了，不算敲门没成。
func TestQueuedKnockLooksAgain(t *testing.T) {
	t.Parallel()
	l := newLab(t, "codex", "none")
	l.r4Use(blindFw(t))
	l.book("turn", rule{"when": "start 1", "code": "甲"}, rule{"when": "fix build", "code": "乙"})
	l.book("check", rule{"when": "甲|", "fails": []string{"build"}, "texts": map[string]string{"build": "缺文件"}})
	l.blind(blind{"job", `/mailbox\.json$`, `proc\.UseMail`, 0, 1})
	l.open()
	l.merge(expect{})
	if n := len(l.blinked()); n != 1 {
		l.fail("没摆成：该有一眼读不了，实际 %d 眼：%v", n, l.blinked())
	}
	if wrong := l.rough(); len(wrong) > 0 {
		l.fail("只是一眼读不了，却：\n  %s", strings.Join(wrong, "\n  "))
	}
	if n := l.count(ev("queue")); n != 1 {
		l.fail("排队敲了 %d 次", n)
	}
}

// TestWaitingHookLooksAgain（B13）：claude 说完了，钩子在等信；检查还没跑完，它有一眼读不了。检查退回了一件事，
// 这时候去敲门，照样是它接着，不另开客户端，不多敲一次。
func TestWaitingHookLooksAgain(t *testing.T) {
	t.Parallel()
	for name, file := range map[string]string{"没有读不了的（对照）": "", "看信": `/wait/.*\.wake$`, "看自己": `/wait/[^/]+\.json$`, "看客户端": `/seats/dev-1\.json$`} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newLab(t, "claude", "none")
			l.r4Use(blindFw(t))
			l.book("turn", rule{"when": "start 1", "code": "甲"}, rule{"when": "fix build", "code": "乙"})
			l.book("check", rule{"when": "甲|", "hold": "查着", "fails": []string{"build"}, "texts": map[string]string{"build": "缺文件"}})
			l.open()
			l.untilLog("在查", 1, holding("查着"))
			if file != "" {
				l.blind(blind{"hook", file, `hook\.Hook `, 0, 1})
				l.poll("等信的钩子有一眼读不了", func() bool { return len(l.blinked()) == 1 })
			}
			l.release("查着")
			l.merge(expect{})
			if wrong := l.rough(); len(wrong) > 0 {
				l.fail("只是一眼读不了，却：\n  %s", strings.Join(wrong, "\n  "))
			}
			if n, exits := l.count(ev("open")), l.count(ev("waiter-exit")); n != 1 || exits != 2 {
				l.fail("客户端开了 %d 个，等信的钩子退了 %d 回（一回接到退回的事，一回交付）", n, exits)
			}
		})
	}
}
