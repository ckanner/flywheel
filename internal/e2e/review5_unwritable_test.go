package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const r5Broken = "摆好的毛病，一起来就崩"

// fullFw 是写不进去的那一版：平常报盘满；场地里有 r5-denied，报没权限。列目录、打开文件也记一笔，看得出一个进程又看了几眼。
// 场地里有 r5-broken，裁判一起来就崩，和写不写得进去是两回事。
// 场地里有 r5-screen，座位的话只到屏幕上，不进文件：在 Rex 里就是这样，靠读那份文件说原因的，到了 Rex 里就说不出。
func fullFw(t *testing.T) string {
	t.Helper()
	const file = "../task/task.go"
	return overlayFw(t, "full", append(r5Glances(), []edit{
		{"../task/fault.go", "Err: syscall.ENOSPC}", `Err: map[bool]syscall.Errno{true: syscall.EACCES, false: syscall.ENOSPC}[func() bool { _, e := os.Stat(Home + "/r5-denied"); return e == nil }()]}`},
		{file, "	f, err := d.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_EXCL, mode)", `	f, err := d.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_EXCL, mode); if e := Writing("建", path); e != nil { if err == nil { f.Close(); d.Remove(tmp) }; err = e }`},
		{file, "	err = d.Rename(tmp, name)", `	err = d.Rename(tmp, name); if e := Writing("改名后", path); err == nil && e != nil { err = e }`},
		{file, "	syncWrite(path, f, append(data, '\\n'))", `	if e := Writing("流水", path); e != nil { f.Write(data[:len(data)/2]); f.Close(); mustWrite(path, e) }; syncWrite(path, f, append(data, '\n'))`},
		{"../../cmd/fw/judge.go", `	status.Enter("重放 events.jsonl")` + "\n", `	status.Enter("重放 events.jsonl")
	if _, e := os.Stat(task.Home + "/r5-broken"); e == nil { panic("` + r5Broken + `") }
`},
		{"../host/open.go", "		c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}\n		CheckOpening()\n", `		if _, e := os.Stat(task.Home + "/r5-screen"); e == nil && role != "run" { c.Stdout, c.Stderr = nil, nil }
` + "		c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}\n		CheckOpening()\n"},
	}...))
}

// looking：下面两条只看、不判，写给人对着日志看的，平常不跑。要看：FW_LOOK=1，再点名。
func looking(t *testing.T) {
	t.Helper()
	if os.Getenv("FW_LOOK") == "" {
		t.Skip("只看，不判，平常不跑。要看：FW_LOOK=1")
	}
}

// 只看，不判：每一处写不进去一次、一直写不进去，各看走到哪一步。
func TestLookWhenUnwritable(t *testing.T) {
	looking(t)
	t.Parallel()
	for _, c := range []struct {
		name, role, file, in string
		skip                 int
	}{
		{"对照", "没有", `^$`, ``, 0},
		{"流水", "judge", `/写/流水`, ``, 5},
		{"现状", "judge", `/写/建.*/state\.json$`, ``, 5},
		{"现状已改名", "judge", `/写/改名后.*/state\.json$`, ``, 5},
		{"信", "judge", `/写/建.*/inbox/`, ``, 0},
		{"信箱登记", "judge", `/写/建.*/mail/mailbox\.json$`, ``, 0},
		{"host.json", "judge", `/写/建.*/tasks/T1/host\.json$`, ``, 0},
		{"judge.json", "judge", `/写/建.*/judge\.json$`, ``, 6},
		{"检查登记，裁判写", "judge", `/写/建.*/jobs/`, ``, 0},
		{"检查登记，组长写", "job", `/写/建.*/jobs/`, ``, 0},
		{"检查登记，worker 写跑完", "job", `/写/建.*/jobs/`, `finishCommand`, 0},
		{"敲门", "judge", `/写/建.*\.wake$`, ``, 0},
		{"run.json", "run", `/写/建.*/run\.json$`, ``, 0},
		{"钩子投信", "hook", `/写/建.*/in/`, ``, 0},
		{"等信登记", "hook", `/写/建.*/wait/`, ``, 0},
		{"座位登记", "seat", `/写/建.*/seats/`, ``, 0},
		{"守护登记", "guard", `/写/建.*-guard\.json$`, ``, 0},
		{"已经起稳", "guard", `/写/建.*/seats/`, ``, 0},
	} {
		for _, times := range []int{1, 0} {
			t.Run(fmt.Sprintf("%s/%d", c.name, times), func(t *testing.T) {
				t.Parallel()
				l := newLab(t, "claude", "none")
				l.r4Use(fullFw(t))
				l.blind(blind{c.role, c.file, c.in, c.skip, times, 0})
				l.writeSpec(l.dir + "/spec.json")
				code, said := l.ctl("open", l.dir+"/spec.json")
				t.Logf("看：open 退出 %d：%s", code, said)
				began, last := time.Now(), ""
				for time.Since(began) < 20*time.Second && last != "deliver" {
					if s, ok := l.tryState(); ok && s.Gate.Wait != nil {
						last = s.Gate.Wait.Kind
					}
					time.Sleep(300 * time.Millisecond)
				}
				t.Logf("看：%.0f 秒走到 %q，碰到 %d 眼；波折：%s", time.Since(began).Seconds(), last, len(l.blinked()), strings.Join(l.rough(), " ‖ "))
				job := func(k string) int { return l.count(func(e entry) bool { return e.Ev == "job" && e.Kind == k }) }
				t.Logf("看：客户端 %d，检查 %d，评审 %d", l.count(ev("open")), job("check"), job("review"))
				s, ok := l.tryState()
				t.Logf("看：现状 ok=%v line=%q needs=%v；run.out 末尾 %q", ok, s.Line, s.NeedsYou, tail(read(l.taskDir()+"/run.out")))
				l.blind()
				code, out := l.ctl("stop")
				t.Logf("看：好了以后停止，退出 %d，停妥=%v：%s", code, l.stopDone(), out)
			})
		}
	}
}

func tail(s string) string {
	if len(s) > 400 {
		return s[len(s)-400:]
	}
	return s
}

// full 起一块场地，盘还没满；rule 说哪一处写不进去，写到第几遍。
func (l *lab) fullOn(role, file string, times int) {
	l.Helper()
	l.blind(blind{role, file, "", 0, times, 0})
}

func (l *lab) lookAt(what string) {
	l.Helper()
	s, ok := l.tryState()
	l.Logf("看：%s：碰到 %d 眼；现状 ok=%v line=%q needs=%v；波折：%s", what, len(l.blinked()), ok, s.Line, s.NeedsYou, strings.Join(l.rough(), " ‖ "))
}

func (l *lab) healed() {
	l.Helper()
	l.blind()
	code, out := l.ctl("stop")
	l.Logf("看：好了以后停止，退出 %d，停妥=%v：%s", code, l.stopDone(), out)
}

// 前一张表没碰到的几处。只看，不判。
func TestLookWhenUnwritableMore(t *testing.T) {
	looking(t)
	t.Parallel()
	fix := func(l *lab, hold bool) {
		l.book("turn", rule{"when": "start 1", "code": "甲"}, rule{"when": "fix build", "code": "乙"})
		r := rule{"when": "甲|", "fails": []string{"build"}, "texts": map[string]string{"build": "缺文件"}}
		if hold {
			r["hold"] = "查着"
		}
		l.book("check", r)
	}
	deliver := func(l *lab, secs int) {
		began, last := time.Now(), ""
		for time.Since(began) < time.Duration(secs)*time.Second && last != "deliver" {
			if s, ok := l.tryState(); ok && s.Gate.Wait != nil {
				last = s.Gate.Wait.Kind
			}
			time.Sleep(300 * time.Millisecond)
		}
		l.Logf("看：%.0f 秒走到 %q；敲门 %d 次、检查 %d 次", time.Since(began).Seconds(), last, l.s5Events("gate.knock"), l.s5Events("check.result"))
	}
	for name, do := range map[string]func(l *lab, times int){
		"敲门的 wake": func(l *lab, times int) {
			fix(l, false)
			l.fullOn("judge", `/写/建.*\.wake$`, times)
			l.open()
			deliver(l, 25)
			l.lookAt("敲门写不进去")
		},
		"等信的登记，之后退回一件": func(l *lab, times int) {
			fix(l, false)
			l.fullOn("hook", `/写/建.*/wait/`, times)
			l.open()
			deliver(l, 25)
			l.lookAt("等信登记写不进去")
		},
		"已经起稳": func(l *lab, times int) {
			l.book("turn", rule{"when": "start 1", "code": "甲", "hold": "站着"})
			l.fullOn("guard", `/写/建.*/seats/`, times)
			l.open()
			l.untilLog("在干", 1, holding("站着"))
			time.Sleep(6 * time.Second)
			l.lookAt("站了六秒")
			l.Logf("看：起稳记了 %d 次；座位登记 %s", l.s5Events("healthy"), read(l.taskDir()+"/seats/dev-1.json"))
			_, judge := l.runs() // 起稳没记上：客户端这时候死，算不算早退
			_ = judge
			var c struct{ PID int }
			_ = c
			l.release("站着")
			deliver(l, 15)
			l.lookAt("放开以后")
		},
		"failure.json": func(l *lab, times int) {
			l.r4Idle()
			l.fullOn("run", `/写/建.*/failure\.json$`, times)
			for i := range 4 {
				until := time.Now().Add(12 * time.Second)
				for time.Now().Before(until) {
					if _, j := l.runs(); j != 0 {
						break
					}
					time.Sleep(50 * time.Millisecond)
				}
				if _, j := l.runs(); j == 0 {
					l.Logf("看：第 %d 次杀以前，裁判 12 秒没回来", i+1)
					break
				}
				l.s3KillJudge()
				time.Sleep(500 * time.Millisecond)
			}
			time.Sleep(5 * time.Second)
			p, j := l.runs()
			l.lookAt("裁判连着被杀")
			l.Logf("看：父 %d 裁判 %d；failure.json=%q；run.out 末尾 %q", p, j, read(l.taskDir()+"/failure.json"), tail(read(l.taskDir()+"/run.out")))
		},
		"命令的答复": func(l *lab, times int) {
			l.r4Idle()
			l.fullOn("judge", `/写/建.*/out/`, times)
			code, out, took := l.r4Timed("pause")
			l.Logf("看：按暂停，%s 后退出 %d：%s", took, code, out)
			l.lookAt("暂停以后")
			p, j := l.runs()
			l.Logf("看：父 %d 裁判 %d；收件夹 %v", p, j, l.names("in"))
			l.blind()
			time.Sleep(3 * time.Second)
			code, out, took = l.r4Timed("resume")
			l.Logf("看：好了再按继续，%s 后退出 %d：%s；暂停收下 %d 次", took, code, out, l.s5Events("ctl.pause"))
		},
	} {
		for _, times := range []int{1, 0} {
			t.Run(fmt.Sprintf("%s/%d", name, times), func(t *testing.T) {
				t.Parallel()
				l := newLab(t, "claude", "none")
				l.r4Use(fullFw(t))
				do(l, times)
				l.healed()
			})
		}
	}
	// 建新任务、开格：两种窗口都看
	for _, where := range []string{"none", "rex"} {
		for _, file := range []string{`/\.opening-[^/]*/mailbox\.json$`, `/\.opening-[^/]*/host\.json$`, `/\.opening-[^/]*/spec\.json$`, `/tasks/T1/host\.json$`, `/tasks/T1/panes/.*/receipt\.json$`} {
			if where == "none" && strings.Contains(file, "receipt") || where == "rex" && host() != "rex" {
				continue
			}
			t.Run("建新任务/"+where+"/"+strings.NewReplacer("/", "_", "\\", "", "[^_]*", "").Replace(file), func(t *testing.T) {
				t.Parallel()
				l := newLab(t, "claude", where)
				l.r4Use(fullFw(t))
				l.blind(blind{"ctl", `/写/建.*` + file, "", 0, 0, 0})
				l.writeSpec(l.dir + "/spec.json")
				code, out, took := l.r4Timed("open", l.dir+"/spec.json")
				l.Logf("看：open %s 后退出 %d：%s", took, code, out)
				l.Logf("看：碰到 %d 眼，剩下 %v，任务里 %v", len(l.blinked()), l.names("../.."), l.names("."))
				if where == "rex" {
					l.Logf("看：格子 %d 个", len(l.blocks()))
				}
				l.blind()
				code, out, took = l.r4Timed("open", l.dir+"/spec.json")
				l.Logf("看：好了再开，%s 后退出 %d：%s", took, code, out)
				if code != 0 {
					code, out, took = l.r4Timed("find")
					l.Logf("看：按找回，%s 后退出 %d：%s", took, code, out)
				}
				deliver(l, 15)
				l.lookAt("最后")
				l.healed()
			})
		}
	}
}

func (l *lab) names(dir string) (all []string) {
	entries, _ := os.ReadDir(filepath.Join(l.taskDir(), dir))
	for _, e := range entries {
		all = append(all, e.Name())
	}
	return
}
