package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// 系统一时读不了一个文件（盘卡了一下、权限闪了一下），不是结论：过一秒再看，三眼都读不了才停下，停的时候说是哪个文件。
// 约定见 docs/files.md“系统读不了”。
//
// 现场不靠掐时间改权限：测试版在每次打开、列目录、看一眼文件之前问一句 task.Reading（internal/task/fault.go），
// 按 unreadable.json 说的让某种进程的某一眼读不了，每一眼都记进 unreadable.log。

// blind 是一条“这一眼读不了”，字段的意思见 internal/task/fault.go。
//
// 场面靠三样认：哪一种进程、哪个文件、第几眼；分不清是哪一处读的，再加上函数名（In）。几个函数名之间一律放开（A.*B），中间多几层、
// 改成闭包都认得出。名字本身要在：测试认哪几个，GPT 的说明里列着，改名要报告。认不出来的报“场面没摆成”，不算程序不对。
type blind struct {
	Role, File, In string
	Skip, Times    int
	Wait           int
}

// blindFw 是会听 unreadable.json 的那一版程序。产品代码里没有这几句，编的时候才加进去。
func blindFw(t *testing.T) string {
	t.Helper()
	const dir, proc = "../task/dir.go", "../task/proc.go"
	at := func(file, head, fail string) edit {
		return edit{file, head, head + " if err := Reading(path); err != nil { " + fail + " };"}
	}
	return overlayFw(t, "blind", []edit{
		at(dir, "func onceOpenFile(path string, flags int, mode os.FileMode) (*os.File, error) {", "return nil, err"),
		at(dir, "func onceStat(path string) (os.FileInfo, error) {", "return nil, err"),
		at(dir, "func onceLstat(path string) (os.FileInfo, error) {", "return nil, err"),
		at(dir, "func onceReadDir(path string) ([]os.DirEntry, error) {", "return nil, err"),
		{"../task/copy.go", "func RemoveCopy(path string, end time.Time) error {", `func RemoveCopy(path string, end time.Time) error { if err := Reading("/删/"+path); err != nil { return err };`},
		{"../task/copy.go", "return removeDirectory(parent, \"tree\", func() error {", `return removeDirectory(parent, "tree", func() error { if err := Reading("/删批/"+path); err != nil { return err };`},
		{dir, "func RemoveAll(path string) error {", `func RemoveAll(path string) error { if err := Reading("/删/"+path); err != nil { return err };`},
		{"../task/tree.go", "tree := FS(dir)", `tree := FS(dir); if e := Reading("/铺/"+dir); e != nil { return e }`},
		{"../proc/mailbox.go", "info, err := os.Lstat(m.Path)", "info, err := os.Lstat(m.Path); if e := task.Reading(m.Path); e != nil { err = e }"},
		{proc, `k, e := unix.SysctlKinfoProc("kern.proc.pid", pid)`, `k, e := unix.SysctlKinfoProc("kern.proc.pid", pid); if Reading("/进程/"+Num(pid)) != nil { e = unix.ENOMEM }`},
		{proc, `group, err := unix.SysctlKinfoProcSlice("kern.proc.pgrp", r.PID)`, `group, err := unix.SysctlKinfoProcSlice("kern.proc.pgrp", r.PID); if Reading("/进程组/"+Num(r.PID)) != nil { err = unix.ENOMEM }`},
		{proc, "id, err := getsid(pid)", `id, err := getsid(pid); if Reading("/会话/"+Num(pid)) != nil { err = unix.ENOMEM }`},
	})
}

// blind 换上这几条规则，以前的作废。几眼是从换上那一刻数起的。
func (l *lab) blind(rules ...blind) {
	l.Helper()
	all := make([]blind, l.blinds, l.blinds+len(rules)) // 以前的位子留着：日志按第几条记，新的不能接着旧的数
	for i := range all {
		all[i].File = "^$"
	}
	l.blinds += len(rules)
	b, err := json.Marshal(append(all, rules...))
	l.ok(err)
	draft := l.home + "/unreadable.new"
	l.write(draft, string(b))
	l.ok(os.Rename(draft, l.home+"/unreadable.json"))
	if slices.ContainsFunc(rules, func(r blind) bool { return r.Times < 0 }) { // 半路没过，也要放开停着的那一个
		l.Cleanup(func() { os.WriteFile(l.home+"/unreadable.json", []byte("[]"), 0o600) })
	}
}

// watch 只记不拦：这种进程看这个文件，每一眼记一笔。
func watch(role, file string) blind { return blind{Role: role, File: file, Skip: 1 << 30} }

// glances 是这种进程看过这个文件的每一眼，读得了读不了的都在：谁、什么时候（毫秒）、哪个文件。
func (l *lab) glances(role, file string) (all []blink) {
	path := regexp.MustCompile(file)
	for line := range strings.Lines(read(l.home + "/unreadable.log")) {
		var b blink
		if k, _ := fmt.Sscan(line, &b.rule, &b.bad, &b.pid, &b.role, &b.at, &b.path); k == 6 && (role == "" || role == b.role) && path.MatchString(b.path) {
			all = append(all, b)
		}
	}
	return
}

// blinked 是读不了的那几眼。
func (l *lab) blinked() (all []blink) {
	for _, b := range l.glances("", "") {
		if b.bad {
			all = append(all, b)
		}
	}
	return
}

type blink struct {
	rule int
	bad  bool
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

// byProcess 按进程分开。
func byProcess(all []blink) map[int][]blink {
	each := map[int][]blink{}
	for _, b := range all {
		each[b.pid] = append(each[b.pid], b)
	}
	return each
}

// rushed 是没隔够就又看的：一眼读不了，同一个进程再看同一个文件，至少隔一秒。
func (l *lab) rushed() (wrong []string) {
	for pid, all := range byProcess(l.glances("", "")) {
		for i, b := range all {
			for _, next := range all[i+1:] {
				if b.bad && next.rule == b.rule && next.path == b.path {
					if gap := next.at - b.at; gap < 900 {
						wrong = append(wrong, fmt.Sprintf("%s %d 读不了 %s，隔 %d 毫秒就又看", b.role, pid, b.path, gap))
					}
					break
				}
			}
		}
	}
	return
}

// unset 是场面没摆成：测试没认出那一眼，或者那一眼没走到。不说明程序对，也不说明程序不对，先看测试。
func (l *lab) unset(format string, args ...any) {
	l.Helper()
	l.fail("场面没摆成（不算程序不对）："+format, args...)
}

// staged 看该读不了的那几眼是不是真的都碰上了。
func (l *lab) staged(want int) {
	l.Helper()
	if all := l.blinked(); len(all) != want {
		l.unset("该有 %d 眼读不了，实际 %d 眼：%v", want, len(all), all)
	}
}

// idles 等父进程又看了 n 眼收件夹（它每 100 毫秒看一眼）：要看“它没有再动手”，等的是它有过机会，不是墙上过了几秒。
// 换规则的时候要带上 watch("run", `/in$`)。父进程没了就不等了。
func (l *lab) idles(n int) {
	l.Helper()
	was := len(l.glances("run", `/in$`))
	l.poll(fmt.Sprintf("父进程又看了 %d 眼收件夹", n), func() bool {
		p, _ := l.runs()
		return p == 0 || len(l.glances("run", `/in$`)) >= was+n
	})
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
		when string // 空的从头就读不了；“站稳以后”等裁判轮询起来才换上，读不了的一定是它主循环里的那一眼
	}{
		{"没有读不了的（对照）", blind{File: "^$"}, ""},
		// 裁判：扫座位、扫检查、等旧组
		{"A1 扫座位前核对原件", blind{"judge", `/tasks/T1$`, `sweepRole\b.*CheckOriginal`, 0, 1, 0}, ""},
		{"A2 列座位登记", blind{"judge", `/seats$`, `sweepRole`, 0, 1, 0}, ""},
		{"A3 扫座位时打开座位锁", blind{"judge", `/dev\.lock$`, `sweepRole`, 0, 1, 0}, ""},
		{"A3 开座位时打开座位锁", blind{"judge", `/dev\.lock$`, `replaceSeat`, 0, 1, 0}, ""},
		{"A4 守护登记", blind{"judge", `/dev-guard\.json$`, `GroupFree`, 0, 1, 0}, ""},
		{"A5 裁判起来先核对原件", blind{"judge", `/tasks/T1$`, `proc\.Sweep\b.*CheckOriginal`, 0, 1, 0}, ""},
		{"A6 扫检查前核对原件", blind{"judge", `/tasks/T1$`, `StopJobs\b.*CheckOriginal`, 0, 1, 0}, ""},
		{"A6 列检查登记", blind{"judge", `/jobs$`, `StopJobs`, 0, 1, 0}, ""},
		{"A8 父进程读故障记录", blind{"run", `/failure\.json$`, `proc\.supervise`, 0, 1, 0}, ""},
		// 读不了一次就崩、就退、就算一次失败的
		{"A7 铺检查用的副本，走目录", blind{"judge", `^/铺/`, ``, 0, 1, 0}, ""},
		// 停没停妥（AR07）：读不了一眼不算“不知道停没停妥”
		{"AR07 父进程进门看停没停妥", blind{"run", `/state\.json$`, `ReadStop`, 0, 1, 0}, ""},
		{"AR07 裁判起来看停没停妥", blind{"judge", `/state\.json$`, `ReadStop`, 0, 1, 0}, ""},
		{"AR07 座位进门看停没停妥", blind{"seat", `/state\.json$`, `ReadStop`, 0, 1, 0}, ""},
		{"B9 列收件夹", blind{"judge", `/in$`, ``, 0, 1, 0}, "站稳以后"},
		{"B10 裁判起来列收件夹", blind{"judge", `/in$`, `main\.main\b.*task\.Files`, 0, 1, 0}, ""},
		{"B10 裁判起来读父进程登记", blind{"judge", `/run\.json$`, `main\.main\b.*proc\.Registration`, 0, 1, 0}, ""},
		{"B10 裁判起来读规格", blind{"judge", `/spec\.json$`, `LoadSpec`, 0, 1, 0}, ""},
		{"B10 裁判起来读 host.json", blind{"judge", `/host\.json$`, `host\.Load`, 0, 1, 0}, ""},
		{"B10 裁判起来读流水", blind{"judge", `/events\.jsonl$`, `main\.replay`, 0, 1, 0}, ""},
		{"B11 检查的结果", blind{"judge", `/result\.json$`, ``, 0, 1, 0}, ""},
		{"B12 组长核对登记", blind{"job", `/jobs/[^/]+\.json$`, `proc\.Job\b.*JobRecord\.current`, 0, 1, 0}, ""},
		{"B12 组长起命令前再核对", blind{"job", `/jobs/[^/]+\.json$`, `proc\.Job\b.*JobRecord\.current`, 1, 1, 0}, ""},
		{"B12 worker 核对登记", blind{"job", `/jobs/[^/]+\.json$`, `runCommand`, 0, 1, 0}, ""},
		{"B12 worker 收尾核对登记", blind{"job", `/jobs/[^/]+\.json$`, `finishCommand`, 0, 1, 0}, ""},
		{"B12 看裁判还在不在", blind{"job", `/judge\.json$`, ``, 0, 1, 0}, ""},
		{"B12 worker 核对编号", blind{"job", `/mailbox\.json$`, `runCommand\b.*CheckInstance`, 0, 1, 0}, ""},
		{"B12 裁判取检查的登记", blind{"judge", `/jobs/[^/]+\.json$`, `JobRecord\.current`, 0, 1, 0}, ""},
		{"B12 裁判收检查的登记", blind{"judge", `/jobs/[^/]+\.json$`, `cleanJob`, 0, 1, 0}, ""},
		{"B14 钩子核对原件", blind{"hook", `/tasks/T1$`, `CheckOriginal`, 0, 1, 0}, ""},
		{"B14 钩子读编号", blind{"hook", `/mailbox\.json$`, `BindInstance`, 0, 1, 0}, ""},
		{"B14 钩子读 host.json", blind{"hook", `/host\.json$`, `BindInstance`, 0, 1, 0}, ""},
		{"B14 钩子读规格", blind{"hook", `/spec\.json$`, `LoadSpec`, 0, 1, 0}, ""},
		{"B14 座位核对原件", blind{"seat", `/tasks/T1$`, `CheckOriginal`, 0, 1, 0}, ""},
		{"B14 座位读编号", blind{"seat", `/mailbox\.json$`, `BindInstance`, 0, 1, 0}, ""},
		{"B14 座位读 host.json", blind{"seat", `/host\.json$`, `BindInstance`, 0, 1, 0}, ""},
		{"B14 座位读规格", blind{"seat", `/spec\.json$`, `LoadSpec`, 0, 1, 0}, ""},
		{"B14 父进程核对原件", blind{"run", `/tasks/T1$`, `main\.main\b.*CheckOriginal`, 0, 1, 0}, ""},
		{"B14 父进程读编号", blind{"run", `/mailbox\.json$`, `BindInstance`, 0, 1, 0}, ""},
		{"B14 父进程读 host.json", blind{"run", `/host\.json$`, `BindInstance`, 0, 1, 0}, ""},
		{"B14 检查核对原件", blind{"job", `/tasks/T1$`, `main\.main\b.*CheckOriginal`, 0, 1, 0}, ""},
		{"B14 检查读编号", blind{"job", `/mailbox\.json$`, `BindInstance`, 0, 1, 0}, ""},
		{"B14 检查读 host.json", blind{"job", `/host\.json$`, `BindInstance`, 0, 1, 0}, ""},
		{"B15 钩子读座位登记", blind{"hook", `/seats/dev-1\.json$`, `hook\.Hook\b.*ClientAt`, 0, 1, 0}, ""},
		{"B15 座位等旧组", blind{"seat", `/dev-guard\.json$`, `GroupFree`, 0, 1, 0}, ""},
		{"B15 座位用信箱", blind{"seat", `/mail/mailbox\.json$`, `UseMail`, 0, 1, 0}, ""},
		{"B15 守护认座位", blind{"guard", `/mail/dev\.json$`, `proc\.Guard`, 0, 1, 0}, ""},
		{"B15 守护记已经起稳", blind{"guard", `/seats/dev-1\.json$`, `proc\.Guard`, 0, 1, 0}, ""},
		{"B16 裁判一起来问进程在不在", blind{"judge", `^/进程/`, ``, 0, 1, 0}, ""},
		{"B16 裁判收钩子时问进程在不在", blind{"judge", `^/进程/`, `receiveHook`, 0, 1, 0}, ""},

		{"B16 裁判列一组", blind{"judge", `^/进程组/`, ``, 0, 1, 0}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			l := newLab(t, "claude", "none")
			l.r4Use(blindFw(t))
			guard := strings.Contains(c.name, "起稳") // 要活过三秒才记“已经起稳”
			if guard || c.when != "" {
				l.book("turn", rule{"when": "start 1", "code": "甲", "hold": "站着"})
			}
			if c.when == "" {
				l.blind(c.rule)
			}
			l.open()
			if guard {
				l.poll("记了已经起稳", func() bool { return l.s5Events("healthy") == 1 })
				l.release("站着")
			}
			if c.when != "" {
				l.untilLog("正干着", 1, holding("站着"))
				l.r5Steady()
				l.blind(c.rule)
				l.poll("主循环里有一眼读不了", func() bool { return len(l.blinked()) == 1 })
				l.release("站着")
			}
			l.merge(expect{})
			l.staged(c.rule.Times)
			wrong := l.quiet()
			if c.rule.Role != "judge" { // 裁判里几件事都要看同一个文件，这一件等着的时候，别的那一件照看；它隔没隔够，看一直读不了的那几条
				wrong = append(wrong, l.rushed()...)
			}
			if len(wrong) > 0 {
				l.fail("只是一眼读不了，却：\n  %s", strings.Join(wrong, "\n  "))
			}
		})
	}
}

// said 是这件事自己的输出里（座位、守护、检查的组长和 worker）提没提到这个文件。
func (l *lab) said(file string) bool {
	found := false
	l.ok(filepath.WalkDir(l.taskDir(), func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(path, ".out") {
			found = found || strings.Contains(read(path), file)
		}
		return nil
	}))
	return found
}

// needsYou 等到停下等人，而且现状说得出是哪个文件。
func (l *lab) needsYou(file string) {
	l.Helper()
	l.poll("停下等人，说得出是 "+file, func() bool {
		s, ok := l.tryState()
		if !ok || !s.NeedsYou {
			return false
		}
		_, all := l.ctl("state")
		return strings.Contains(all, file)
	})
}

// threeEach 看读不了的进程：看满三眼才退，每眼至少隔一秒。还在看的不算；没看满就被下一代换掉的也可能有，所以要的是有看满三眼的。
// 同一个文件有两处要看（核对原件就是），一处三眼、换一处再三眼，不算错；再多就是没有数。
func (l *lab) threeEach() {
	l.Helper()
	all, full := byProcess(l.blinked()), 0
	if len(all) == 0 {
		l.unset("一眼都没有读不了")
	}
	for pid, one := range all {
		switch n := looks(one); {
		case n > 6:
			l.fail("%s %d 看了三眼还一直看，一共 %d 眼：%v", one[0].role, pid, n, one)
		case n >= 3 && born(pid) == 0:
			full++
		}
	}
	if full == 0 {
		l.fail("该看三眼、每眼隔一秒才退，没有一个看满：%v", all)
	}
}

// TestThreeUnreadableLooksStop：一直读不了，隔一秒看一眼，三眼都不行才停下等人，现状说得出是哪个文件。看的是人看得见的结果：
// 停了没有、话里点没点名、好了以后接不接着干；哪个进程活着、记在哪份文件里，不管。
// 裁判干着活的时候读不了，它自己停下等人；刚起来那一段就读不了的，当不成裁判，带着原因退，三次就不再起，由父进程停住等人。
func TestThreeUnreadableLooksStop(t *testing.T) {
	t.Parallel()
	const working, starting = "resume", "find" // 好了以后按哪一条接着干
	for _, c := range []struct {
		name, how, says string
		rule            blind
	}{
		{"A1 扫座位前核对原件", working, "/tasks/T1", blind{"judge", `/tasks/T1$`, `sweepRole\b.*CheckOriginal`, 0, 0, 0}},
		{"A2 列座位登记", working, "/seats", blind{"judge", `/seats$`, `sweepRole\b`, 0, 0, 0}},
		{"A3 打开座位锁", working, "/dev.lock", blind{"judge", `/dev\.lock$`, ``, 0, 0, 0}},
		{"A4 守护登记", working, "/dev-guard.json", blind{"judge", `/dev-guard\.json$`, `GroupFree`, 0, 0, 0}},
		{"A6 列检查登记", working, "/jobs", blind{"judge", `/jobs$`, `StopJobs\b`, 0, 0, 0}},
		{"A7 铺检查用的副本，走目录", working, "/rounds/", blind{"judge", `^/铺/`, ``, 0, 0, 0}},
		{"B9 列收件夹", working, "/tasks/T1/in", blind{"judge", `/in$`, ``, 0, 0, 0}},
		{"B11 检查的结果", working, "/result.json", blind{"judge", `/result\.json$`, ``, 0, 0, 0}},
		{"B16 裁判列一组", working, "", blind{"judge", `^/进程组/`, ``, 0, 0, 0}},
		{"A5 裁判起来先核对原件", starting, "/tasks/T1", blind{"judge", `/tasks/T1$`, `proc\.Sweep\b.*CheckOriginal`, 0, 0, 0}},
		{"B10 裁判起来读规格", starting, "/spec.json", blind{"judge", `/spec\.json$`, `LoadSpec`, 0, 0, 0}},
		{"B10 裁判起来读流水", starting, "/events.jsonl", blind{"judge", `/events\.jsonl$`, `main\.replay`, 0, 0, 0}},
		{"AR07 裁判起来看停没停妥", starting, "/state.json", blind{"judge", `/state\.json$`, `ReadStop`, 0, 0, 0}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			l := newLab(t, "claude", "none")
			l.r4Use(blindFw(t))
			busy := strings.HasPrefix(c.name, "B9")
			if busy { // 等它轮询起来再换上：起来那一段也列收件夹，那是另一回事
				l.book("turn", rule{"when": "start 1", "code": "甲", "hold": "站着"})
				l.open()
				l.untilLog("正干着", 1, holding("站着"))
				l.r5Steady()
				l.blind(c.rule, watch("run", `/in$`))
			} else {
				l.blind(c.rule, watch("run", `/in$`))
				l.writeSpec(l.dir + "/spec.json")
				code, said := l.ctl("open", l.dir+"/spec.json") // 有的一起来就停下，open 答什么看下面那几句
				t.Logf("open 退出 %d：%s", code, said)
			}
			l.needsYou(c.says)
			before := l.blinked()
			if c.how == working {
				at := l.stoppedAt()
				n := looks(slices.DeleteFunc(before, func(b blink) bool { return b.at > at }))
				if n < 3 || n > 6 { // 有两处要看的，一处三眼
					l.fail("停下来以前该看三眼、每眼隔一秒，实际 %d 眼：%v", n, l.blinked())
				}
			} else {
				l.threeEach()
				l.idles(25)
				if now := l.blinked(); len(byProcess(now)) != len(byProcess(before)) || len(byProcess(now)) > 3 {
					l.fail("停下等人了，裁判还在一直重起，一共 %d 个", len(byProcess(now)))
				}
			}
			if n := l.s5Events("cleanup"); n != 0 {
				l.fail("只是读不了，却记成没收完")
			}
			l.blind()
			if busy {
				l.release("站着")
			}
			l.must(c.how)
			l.merge(expect{})
		})
	}
}

// stoppedAt 是流水里记下“连着三回读不明，停下来”的那一刻。
func (l *lab) stoppedAt() int64 {
	l.Helper()
	for line := range strings.Lines(read(l.taskDir() + "/events.jsonl")) {
		var e struct {
			At   int64
			Kind string
		}
		if json.Unmarshal([]byte(line), &e) == nil && e.Kind == "unreadable" {
			return e.At
		}
	}
	l.fail("停下等人了，流水里没记是读不明停的（unreadable）")
	return 0
}

// TestShortLivedProcessesLookThreeTimes：座位、守护、检查的组长和 worker 没有下一轮，读不了就在原地再看，也是隔一秒、三眼；
// 都不行才退，退的时候说是哪个文件。
// 登记过自己的、检查，换谁来都读不了，连着几次就停下等人，好了以后按一下；座位连自己都没来得及登记就退的，照旧过了 ms.seat 换一代，
// 好了自己就接上，不用按。
func TestShortLivedProcessesLookThreeTimes(t *testing.T) {
	t.Parallel()
	const itself, press = false, true
	for _, c := range []struct {
		name, says string
		rule       blind
		press      bool // 停下等人以后要按继续
	}{
		{"座位核对原件", "/tasks/T1", blind{"seat", `/tasks/T1$`, `CheckOriginal`, 0, 0, 0}, itself},
		{"座位读规格", "/spec.json", blind{"seat", `/spec\.json$`, `LoadSpec`, 0, 0, 0}, itself},
		{"座位看停没停妥", "/state.json", blind{"seat", `/state\.json$`, `ReadStop`, 0, 0, 0}, itself},
		{"座位等旧组", "/dev-guard.json", blind{"seat", `/dev-guard\.json$`, ``, 0, 0, 0}, press},
		{"守护认座位", "/mail/dev.json", blind{"guard", `/mail/dev\.json$`, ``, 0, 0, 0}, press},
		{"组长核对登记", "/jobs/", blind{"job", `/jobs/[^/]+\.json$`, `proc\.Job\b.*JobRecord\.current`, 0, 0, 0}, press},
		{"worker 核对登记", "/jobs/", blind{"job", `/jobs/[^/]+\.json$`, `runCommand\b`, 0, 0, 0}, press},
		{"检查核对原件", "/tasks/T1", blind{"job", `/tasks/T1$`, `CheckOriginal`, 0, 0, 0}, press},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			l := newLab(t, "claude", "none")
			// 看满了退，点了文件名就行，前头带不带 panic 不管；守护退了，等它就绪的座位跟着报一句
			l.planned, l.plannedTimes, l.knockOn = "panic: open ", 50, "panic: 等待 dev 守护进程 "
			l.spec["ms"].(map[string]int)["seat"] = 10000
			l.r4Use(blindFw(t))
			l.blind(c.rule)
			l.writeSpec(l.dir + "/spec.json")
			l.ctl("open", l.dir+"/spec.json")
			if c.press {
				l.until("停下等人", func(s status) bool { return s.NeedsYou })
			}
			l.poll("读不了的都退了", func() bool {
				all := byProcess(l.blinked())
				for pid := range all {
					if born(pid) != 0 {
						return false
					}
				}
				return len(all) > 0
			})
			l.threeEach()
			if !l.said(c.says) {
				l.fail("三眼都读不了才退的，没说是哪个文件（%s）", c.says)
			}
			l.blind()
			if c.press {
				l.must("resume")
			}
			l.merge(expect{})
		})
	}
}

// TestHookLooksThreeTimes：钩子也是在原地再看，三眼都读不了才退，不超过它自己的期限：期限短的，到期就退，不硬看满三眼。
// 消息虽然没送到，座位、检查都不受牵连。
func TestHookLooksThreeTimes(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ limit, least, most int }{"期限够长": {30000, 3, 3}, "期限只够看两眼": {1500, 1, 2}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newLab(t, "claude", "none")
			l.spec["ms"].(map[string]int)["hook"] = c.limit
			l.r4Use(blindFw(t))
			l.blind(blind{"hook", `/seats/dev-1\.json$`, `hook\.Hook\b.*ClientAt`, 0, 0, 0})
			l.writeSpec(l.dir + "/spec.json")
			l.ctl("open", l.dir+"/spec.json")
			var one []blink
			l.poll("有一个钩子看完退了", func() bool {
				for pid, all := range byProcess(l.blinked()) {
					if born(pid) == 0 {
						one = all
						return true
					}
				}
				return false
			})
			if n := looks(one); n < c.least || n > c.most {
				l.fail("钩子的期限是 %d 毫秒，该看 %d 到 %d 眼、每眼隔一秒，实际 %d 眼：%v", c.limit, c.least, c.most, n, one)
			}
			l.blind()
			l.settled()
		})
	}
}

// TestUnreadableStateIsLookedAtAgain（AR07）：裁判死了，父进程要先看停没停妥，才能再起一个。系统有一眼读不了 state.json：过一秒再看，
// 照样重起，不叫人。一直读不了，看满三眼才停住等人，点名文件；没看清以前，裁判一个都不起。
// “只有一眼”那几格现在就是绿的（碰巧：重起以前本来就要隔一秒），看住的是改完以后别变成一眼就停住。
func TestUnreadableStateIsLookedAtAgain(t *testing.T) {
	for _, c := range []struct {
		name, again string
		times       int
	}{{"只有一眼", "", 1}, {"一直读不了，按找回", "find", 0}, {"一直读不了，按继续", "resume", 0}} {
		t.Run(c.name, func(t *testing.T) {
			r4Doors(t, "none", func(t *testing.T, l *lab) {
				l.r4Use(blindFw(t))
				l.r4Idle()
				parent, judge := l.runs()
				l.blind(blind{"run", `/state\.json$`, ``, 0, c.times, 0}, watch("run", `/in$`), watch("judge", `/run\.json$`))
				l.kill(judge, born(judge))
				if c.times == 1 {
					l.poll("又起了一个裁判", func() bool { p, j := l.runs(); return p == 0 || p == parent && j != 0 && j != judge })
					l.staged(1)
					if wrong := l.rushed(); len(wrong) != 0 {
						l.fail("%v", wrong)
					}
				} else {
					l.needsYou("/state.json")
					l.idles(15)
					n := looks(l.blinked())
					l.idles(25)
					if now := looks(l.blinked()); n < 3 || n > 6 || now != n { // 两处要看，一处三眼
						l.fail("该看三眼、每眼隔一秒，然后等着，实际 %d 眼，又过一阵 %d 眼：%v", n, now, l.blinked())
					}
					if p, j := l.runs(); p != parent || j != 0 || len(l.glances("judge", "")) != 0 {
						l.fail("不知道停没停妥，该是父进程 %d 停住等人，现在飞轮 %d、裁判 %d，起过 %d 眼", parent, p, j, len(l.glances("judge", "")))
					}
					if strings.Contains(read(l.taskDir()+"/failure.json"), "state.json") {
						l.fail("停住等人写进了 failure.json：%s", read(l.taskDir()+"/failure.json"))
					}
					l.blind()
					l.must(c.again)
				}
				l.merge(expect{})
			})
		})
	}
}

// TestUnreadableFailureRecordParksTheParent（A8、AR08）：父进程一起来就要读 failure.json。真有一份、一直读不了：看满三眼，停住等人，
// 现状点名文件，原件一个字不动。现状那边读得了、父进程读不了的也一样：停住这件事要落在 state 读得到的地方，不能只有父进程自己知道。
// 还读不了的时候按找回，看满三眼再答；读得了以后按找回，接着干。
func TestUnreadableFailureRecordParksTheParent(t *testing.T) {
	const old = `{"Judge":{"pid":1,"born":1,"block":""},"Role":"judge","Phase":"轮询","Reason":"旧原因","At":7,"Recovered":8,"Count":1,"Held":false,"Retry":""}`
	for _, shut := range []bool{false, true} { // 真的不让读，谁都读不了；还是只有父进程碰上了
		t.Run(map[bool]string{false: "只有父进程读不了", true: "谁都读不了"}[shut], func(t *testing.T) {
			r4Doors(t, "none", func(t *testing.T, l *lab) {
				l.r4Use(blindFw(t))
				l.r4Idle()
				args, env := l.sameRun()
				l.killBoth()
				path := l.taskDir() + "/failure.json"
				l.write(path, old)
				open := func() { l.ok(os.Chmod(path, 0o600)) }
				l.Cleanup(func() { os.Chmod(path, 0o600) })
				rules := []blind{watch("run", `/failure\.json$`), watch("run", `/in$`), watch("judge", `/run\.json$`)}
				if shut {
					l.ok(os.Chmod(path, 0))
				} else {
					rules[0].Skip = 0
				}
				l.blind(rules...)
				c := exec.Command(l.fw, args...)
				c.Env, c.Dir = append(l.env(), env...), l.dir
				l.ok(c.Start())
				gone := make(chan struct{})
				go func() { c.Wait(); close(gone) }()
				l.Cleanup(func() { c.Process.Kill(); <-gone })
				parent := 0 // 等信的钩子也会去起一个，抢到 run.lock 的才算数，另一个自己退
				count := func() int { return looks(byProcess(l.glances("run", `/failure\.json$`))[parent]) }
				parked := func(what string, seen int) {
					l.Helper()
					l.poll(what+"，看满了三眼", func() bool {
						if p, _ := l.runs(); p != 0 && seen == 3 {
							parent = p
						}
						return parent != 0 && count() >= seen
					})
					l.needsYou("/failure.json")
					l.idles(15)
					n := count()
					l.idles(25)
					if now := count(); n < seen || n > seen+3 || now != n {
						l.fail("%s，一共该看 %d 眼、每眼隔一秒，然后等着，实际 %d 眼，又过一阵 %d 眼", what, seen, n, now)
					}
					if p, _ := l.runs(); p != parent || len(l.glances("judge", "")) != 0 {
						l.fail("%s，该停住等人，现在飞轮 %d（原来 %d），起过裁判=%v", what, p, parent, len(l.glances("judge", "")) != 0)
					}
				}
				parked("起来以后读不了故障记录", 3)
				if !shut { // 找回那条命令自己也要读它，谁都读不了的时候它当场就说了
					before := count()
					if code, out := l.ctl("find"); code == 0 || !strings.Contains(out, "/failure.json") {
						l.fail("还读不了就按找回，退出 %d，该说是哪个文件：%s", code, out)
					}
					parked("按了找回还是读不了", before+3)
				}
				open()
				if now := read(path); now != old {
					l.fail("读不了的原件被动过：\n原来 %s\n现在 %s", old, now)
				}
				l.blind()
				l.must("find")
				l.merge(expect{})
			})
		})
	}
}

// TestCommandsYouTypeLookOnce（丙 3）：人敲的命令自己读不了，当场说是哪个文件，不在那儿等着看第二眼：再敲一次就是重试。
// 现在就是这样，这一条看住它不被“看三眼”带着改了。
func TestCommandsYouTypeLookOnce(t *testing.T) {
	t.Parallel()
	l := newLab(t, "claude", "none")
	l.r4Use(blindFw(t))
	l.r4Idle()
	for _, op := range []string{"find", "resume", "pause", "state"} {
		for file, says := range map[string]string{`/tasks/T1$`: "/tasks/T1", `/host\.json$`: "/host.json"} {
			if (op == "pause" || op == "state") && says == "/host.json" {
				continue // 用不着它，读不了也照样暂停、照样看得到现状
			}
			l.blind(blind{"ctl", file, ``, 0, 0, 0})
			before := len(l.blinked())
			code, out := l.ctl(op)
			mine := l.blinked()[before:]
			if len(mine) == 0 {
				l.unset("按 %s，没去看 %s：%s", op, file, out)
			}
			for pid, all := range byProcess(mine) {
				if n := looks(all); n != 1 {
					l.fail("按 %s 读不了 %s，进程 %d 看了 %d 眼：%v", op, file, pid, n, all)
				}
			}
			if code == 0 && op != "state" || !strings.Contains(out, says) {
				l.fail("按 %s 读不了 %s，退出 %d，没说是哪个文件：%s", op, file, code, out)
			}
		}
	}
	l.blind()
	l.merge(expect{})
}

// TestStopLooksAgain：按停止的时候，收检查、收座位要看的东西一眼读不了，也收得掉、答得成；
// 一直读不了，在 8 秒里最多看三眼，照旧说清剩了什么、是哪个文件，好了再按一次就停妥。
func TestStopLooksAgain(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, says string
		rule       blind
	}{
		{"核对原件", "/tasks/T1", blind{"judge", `/tasks/T1$`, `StopJobs\b.*CheckOriginal`, 1, 1, 0}},
		{"列检查登记", "/jobs", blind{"judge", `/jobs$`, `StopJobs`, 1, 1, 0}},
		{"检查的登记", "/jobs/", blind{"judge", `/jobs/[^/]+\.json$`, `cleanJob`, 0, 1, 0}},
		{"列座位登记", "/seats", blind{"judge", `/seats$`, `sweepRoles?\b.*sweepRole`, 0, 1, 0}},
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
					l.unset("一眼都没有读不了（停止退出 %d）：%s", code, out)
				}
				if always {
					if code == 0 || code == 5 || !strings.Contains(out, c.says) { // 5 是十秒里没答
						l.fail("一直读不了，停止该退出非 0、说清是哪个文件（%s），退出的是 %d：%s", c.says, code, out)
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
	l.blind(blind{"run", `/failure\.json$`, ``, 0, 1, 0})
	if code, out := l.ctl("find"); code != 0 {
		l.fail("一眼读不了，找回就退出 %d：%s", code, out)
	}
	l.staged(1)
	l.merge(expect{})
}

// TestFrozenCopyLooksAgain（A7）：起检查前铺一份代码副本，git 有一回说读不了（退出 128），下一眼就好了：不停下等人，检查只跑一次。
// 这一条现在就是绿的（那条错由裁判那一眼接住了），留着防回归；走目录读不了的那一种在上面两张表里，现在是红的。
func TestFrozenCopyLooksAgain(t *testing.T) {
	t.Parallel()
	l := newLab(t, "claude", "none")
	once := l.s8SlowGit() + ".once"
	fail := `case "$*" in *checkout-index*) if ! test -e ` + once + `; then : > ` + once + `; echo "fatal: unable to read" >&2; exit 128; fi;; esac` + "\n"
	l.ok(os.WriteFile(l.home+"/s4-git", []byte(strings.Replace(read(l.home+"/s4-git"), "\n", "\n"+fail, 1)), 0o700))
	l.open()
	l.merge(expect{})
	if _, err := os.Stat(once); err != nil {
		l.unset("铺副本的那条 git 没有失败过")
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
	l.blind(blind{"job", `/mailbox\.json$`, `proc\.UseMail`, 0, 1, 0})
	l.open()
	l.merge(expect{})
	l.staged(1)
	if wrong := append(l.rough(), l.rushed()...); len(wrong) > 0 {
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
			l.spec["ms"].(map[string]int)["lost"] = 5000 // 读不了要隔一秒再看：判“没送到”的期限得比这长，不然是场面自己打架
			l.r4Use(blindFw(t))
			l.book("turn", rule{"when": "start 1", "code": "甲"}, rule{"when": "fix build", "code": "乙"})
			l.book("check", rule{"when": "甲|", "hold": "查着", "fails": []string{"build"}, "texts": map[string]string{"build": "缺文件"}})
			l.open()
			l.untilLog("在查", 1, holding("查着"))
			l.poll("等信的钩子活过了平常钩子的期限", func() bool { // 等信的不归那个期限管
				return l.count(func(e entry) bool {
					return e.Ev == "waiter" && born(e.Pid) == e.Born && time.Now().UnixNano()-e.Born > 6e9
				}) == 1
			})
			if file != "" {
				l.blind(blind{"hook", file, `hook\.Hook\b`, 0, 1, 0})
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
