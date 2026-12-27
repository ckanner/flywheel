package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// 停止是最后的手段：每次都真的试，试完就走，动登记时守着锁，剩了什么照实说。

// later 在后台敲一条，不等它。返回的函数等它回话。
func (l *lab) later(args ...string) func() (int, string) {
	l.Helper()
	var out bytes.Buffer
	c := exec.Command(l.fw, append([]string{"ctl"}, args...)...)
	c.Env, c.Dir, c.Stdout, c.Stderr, c.WaitDelay = l.env(), l.dir, &out, &out, time.Second
	l.ok(c.Start())
	done := make(chan struct{})
	go func() { c.Wait(); close(done) }()
	l.Cleanup(func() { c.Process.Kill(); <-done })
	return func() (int, string) {
		l.Helper()
		select {
		case <-done:
		case <-time.After(40 * time.Second):
			l.fail("敲 fw ctl %v，40 秒没回话", args)
		}
		return c.ProcessState.ExitCode(), out.String()
	}
}

// holdRex 换上一个 rex。hold 以后，参数对得上的头一条停在做之前；judge 是只拦裁判发的，还是只拦别人发的。held 是停住了没有，release 放它走。
func (l *lab) holdRex(judge bool) (hold func(pattern string), held func() bool, release func()) {
	l.Helper()
	l.rexBin = l.dir + "/rex"
	at := l.dir + "/hold"
	script := func(pattern string) {
		l.write(l.rexBin+".new", `#!/bin/sh
case "$*" in `+pattern+`)
	case "$(ps -ww -o command= -p $PPID)" in *"/fw judge "*) judge=true ;; *) judge=false ;; esac
	if test $judge = `+strconv.FormatBool(judge)+` && mkdir '`+at+`' 2>/dev/null; then while ! [ -e '`+at+`/go' ]; do sleep 0.05; done; fi ;;
esac
exec '`+rexApp+`' "$@"
`)
		l.ok(os.Chmod(l.rexBin+".new", 0o700))
		l.ok(os.Rename(l.rexBin+".new", l.rexBin))
	}
	script("一条也不停")
	l.Cleanup(func() { // 中途没过也放停着的走，不然它一直等着
		if _, err := os.Stat(at); err == nil {
			l.write(at+"/go", "")
		}
	})
	return script, func() bool { _, err := os.Stat(at); return err == nil }, func() { l.write(at+"/go", "") }
}

func (l *lab) stopDone() bool {
	var s struct{ StopComplete bool }
	return json.Unmarshal([]byte(read(l.taskDir()+"/state.json")), &s) == nil && s.StopComplete
}

// halt 按一次停止，前后把 failure.json 整个比一遍：为停止起的那一回，成不成都不动它。
func (l *lab) halt() (int, string) {
	l.Helper()
	before := read(l.taskDir() + "/failure.json")
	code, out := l.ctl("stop")
	if after := read(l.taskDir() + "/failure.json"); after != before {
		l.fail("按停止（退出 %d）动了 failure.json：\n原来 %s\n现在 %s", code, before, after)
	}
	return code, out
}

// r5Over 停妥了，现状只说已停止，不拿以前的故障当现状、不叫人来。
func (l *lab) r5Over() {
	l.Helper()
	var s struct {
		Line         string
		Needs        bool `json:"needs_you"`
		StopComplete bool
	}
	_, all := l.ctl("state")
	if err := json.Unmarshal([]byte(all), &s); err != nil || !s.StopComplete || s.Line != "已停止" || s.Needs {
		l.fail("停妥了，现状该只说已停止：%s", all)
	}
}

// r5Panes 是现状里说的“还剩哪几格”。
func (l *lab) r5Panes() string {
	l.Helper()
	var s struct{ PaneWarning string }
	_, all := l.ctl("state")
	l.ok(json.Unmarshal([]byte(all), &s))
	return s.PaneWarning
}

// r5Left 停止说的和真剩下的要对得上：剩了的每一格都说了，要么说格号，要么说清是哪个文件认不出来；一格没剩，就不提窗格。
// Rex 连得上，不许把没关成赖给它。blame 是真的连不上，可以。
func (l *lab) r5Left(said string, blame bool) (left []block) {
	l.Helper()
	if l.host != "rex" {
		if !strings.Contains(said, "host.json") && (strings.Contains(said, "窗格") || strings.Contains(said, "Rex")) {
			l.fail("不开 Rex，却说起窗格：%s", said)
		}
		return nil
	}
	left = l.blocks()
	if !blame && strings.Contains(said, "Rex 恢复后") {
		l.fail("Rex 好好的，却说等它恢复：%s", said)
	}
	if len(left) == 0 && strings.Contains(said, "窗格") && !strings.Contains(said, "host.json") {
		l.fail("一格没剩，却说起窗格：%s", said)
	}
	for _, b := range left {
		if strings.Contains(said, b.ID+" 不是飞轮开的") && len(left) == 1 && strings.Contains(said, "关掉就行") {
			l.fail("剩下的只有不是飞轮开的那一格，却叫人关掉：%s", said)
		}
		if !strings.Contains(said, b.ID) && !strings.Contains(said, "host.json") && !strings.Contains(said, "格号未确认") {
			l.fail("剩下 %s（%s），一个字没说：%q", b.ID, b.Args, said)
		}
	}
	return left
}

// killedClosing 裁判不在，停止停妥了、关格关到 pattern 那一步，飞轮的进程全被杀了；再按一次。
func (l *lab) killedClosing(pattern string) (int, string) {
	l.Helper()
	l.killBoth()
	hold, held, release := l.holdRex(false)
	hold(pattern)
	l.later("stop", l.task)
	l.poll("关格关到一半", func() bool { return held() && l.stopDone() })
	for _, p := range l.procs() {
		if strings.HasPrefix(p.Args, l.fw+" ") {
			if at := born(p.Pid); at != 0 {
				l.kill(p.Pid, at)
			}
		}
	}
	release()
	return l.halt()
}

// stopOnly 是有没有只管停机的那一份还留着。
func (l *lab) stopOnly() bool {
	for _, p := range l.procs() {
		if strings.HasPrefix(p.Args, l.fw+" run ") && strings.Contains(p.Args, "--stop=") {
			return true
		}
	}
	return false
}

// r5Way 是停止的一条路。摆好以后按停止，看四样：停成没有、剩了哪几格、说了什么、退出码。再按一次，都该是成的。
// 前面的号是评审列的那 26 条。02、04 是 01、03 开 Rex 的那一半，10 是每一条最后都再按的那一次；
// 09（host.json 坏了哪一项）的格子多，另成一张表：TestStopAndReleaseAreNotStoppedByTheAddress。
type r5Way struct {
	name  string
	host  string                              // 空的两种都跑
	do    func(l *lab) (code int, out string) // 摆好，按停止
	left  int                                 // 剩几格
	gone  bool                                // 停好的时候 Rex 还没回来，剩几格这时数不了
	blame bool                                // 真是 Rex 连不上、不答话，可以说等它恢复
	says  []string                            // 话里要有
	keep  bool                                // 不是飞轮开的，再按一次也还留着、还要说
	told  bool                                // 格号未确认的：再按一次就是看过了，格子还留着，话不再提
	code  int                                 // 退出码，不是 0 就是没停成
	alive bool                                // 不归它停的，客户端一下没动
	fresh bool                                // 停的时候任务还没开完
	copy  bool                                // 停妥的一件的复制品：现状是停妥的，按多少次停止都拒绝，一格也不关
	next  func(l *lab)                        // 再按一次之前另外要做的
}

func r5Ways() []r5Way {
	stop := func(l *lab) (int, string) { l.Helper(); return l.halt() }
	dead := func(more func(l *lab)) func(l *lab) (int, string) { // 裁判不在
		return func(l *lab) (int, string) {
			l.Helper()
			l.killBoth()
			if more != nil {
				more(l)
			}
			return l.halt()
		}
	}
	pane := func(l *lab, role string, change func(h, p map[string]any)) { // 改 host.json 里那一格的登记
		var h map[string]any
		l.ok(json.Unmarshal([]byte(read(l.taskDir()+"/host.json")), &h))
		p := h["Panes"].(map[string]any)[role].(map[string]any)
		change(h, p)
		b, err := json.Marshal(h)
		l.ok(err)
		l.write(l.taskDir()+"/host.json", string(b))
	}
	ids := func(l *lab) (run, dev string) {
		r, d := l.pane("run"), l.pane("dev")
		if r == nil || d == nil {
			l.fail("没摆成：两格没开全")
		}
		return r.ID, d.ID
	}
	// while 裁判不在，另一条命令（judge：它叫起来的裁判）正办到 pattern 那一步，这时按停止；停妥了再放它接着走。
	// 拦的是裁判，那条命令可能早就办完了，说成了没错；拦的是它自己，就不许说成了。
	while := func(judge bool, pattern string, other func(l *lab) func() (int, string)) func(l *lab) (int, string) {
		return func(l *lab) (int, string) {
			l.Helper()
			hold, held, release := l.holdRex(judge)
			hold(pattern)
			wait := other(l)
			l.poll("那一条办到一半", held)
			done := l.later("stop", l.task)
			l.poll("停妥了", l.stopDone)
			release()
			code, out := done()
			c, said := wait()
			if c == 0 && !judge || strings.Contains(said, "panic") {
				l.fail("停掉的事，还在开的那一条说开成了（退出 %d）：%s", c, said)
			}
			l.poll("都退了", l.noRun)
			return code, out
		}
	}
	opening := func(pattern string) func(l *lab) (int, string) {
		return while(false, pattern, func(l *lab) func() (int, string) {
			l.writeSpec(l.dir + "/spec.json")
			return l.later("open", l.task, l.dir+"/spec.json")
		})
	}
	during := func(f func(l *lab) (int, string)) func(l *lab) (int, string) {
		return func(l *lab) (int, string) { l.Helper(); l.killBoth(); return f(l) }
	}
	find := func(l *lab) func() (int, string) { return l.later("find", l.task) }
	broken := func(l *lab) (good string) { // 裁判怎么也起不来
		good = read(l.taskDir() + "/spec.json")
		l.write(l.taskDir()+"/spec.json", good[:len(good)/2])
		return good
	}
	heldBy := func(l *lab) (good string) { // 连败三次，父进程停住等人
		good = broken(l)
		l.s3KillJudge()
		l.poll("连着失败三次、停了重启", func() bool { return l.s3Failure().Held })
		return good
	}
	bad := func(how string) func(alive bool) func(l *lab) (int, string) {
		return func(alive bool) func(l *lab) (int, string) {
			return func(l *lab) (int, string) {
				l.Helper()
				if !alive {
					l.killBoth()
				}
				l.write(l.rexBin, "#!/bin/sh\n"+how+"\n")
				return l.halt()
			}
		}
	}
	hung, half := bad("exec sleep 60"), bad(`printf '{"sessions":[{"sess'`)
	odd := func(change func(l *lab, h, p map[string]any)) func(l *lab) (int, string) {
		return dead(func(l *lab) { pane(l, "dev", func(h, p map[string]any) { change(l, h, p) }) })
	}
	return []r5Way{
		{name: "01 裁判活着", do: stop},
		{name: "03 裁判不在", do: dead(nil)},
		{name: "05 裁判不在，Rex 没了", host: "rex", gone: true, blame: true, says: []string{"Rex 恢复后"}, do: func(l *lab) (int, string) {
			run, dev := ids(l)
			l.saved()
			l.stopRex(true)
			l.poll("都没了", l.noRun)
			code, out := l.halt()
			if !strings.Contains(out, run) || !strings.Contains(out, dev) {
				l.fail("没说剩下 %s、%s：%s", run, dev, out)
			}
			return code, out
		}, next: func(l *lab) { l.startRex() }},
		{name: "06 Rex 不答话，裁判活着", host: "rex", do: hung(true), left: 2, says: []string{"时间不够"}},
		{name: "06 Rex 不答话，裁判不在", host: "rex", do: hung(false), left: 2, says: []string{"时间不够"}},
		{name: "07 Rex 只答一半，裁判活着", host: "rex", do: half(true), left: 2},
		{name: "07 Rex 只答一半，裁判不在", host: "rex", do: half(false), left: 2},
		{name: "08 关了一格，关第二格时 Rex 不干了", host: "rex", left: 1, do: func(l *lab) (int, string) {
			l.write(l.rexBin, `#!/bin/sh
case "$*" in *"block close"*) mkdir '`+l.dir+`/关过一格' 2>/dev/null || { echo 不干了 >&2; exit 1; } ;; esac
exec '`+rexApp+`' "$@"
`)
			return l.halt()
		}, says: []string{"不干了"}},
		{name: "08 Rex 好好的，关一格很慢，自己的期限先到", host: "rex", left: 2, says: []string{"时间不够", "FW_HOME=", "fw ctl stop T1"}, do: func(l *lab) (int, string) {
			l.Cleanup(func() { l.write(l.dir+"/放", "") }) // 中途没过也放它走，不然它一直等着
			// 整段包在一对括号里：sh 先读完再做，做到一半换掉这个文件也不碍它
			l.write(l.rexBin, `#!/bin/sh
{
case "$*" in *"block close"*) while ! [ -e '`+l.dir+`/放' ]; do sleep 0.05; done ;; esac
exec '`+rexApp+`' "$@"
}
`)
			return l.halt()
		}, next: func(l *lab) { l.write(l.dir+"/放", "") }},
		{name: "11 停过了，host.json 坏了再停", host: "rex", says: []string{"任务已停止", "host.json"}, do: func(l *lab) (int, string) {
			l.must("stop")
			l.write(l.taskDir()+"/host.json", "{")
			code, out := l.halt()
			if got := read(l.taskDir() + "/host.json"); got != "{" {
				l.fail("坏了的 host.json 被改写了：%s", got)
			}
			return code, out
		}},
		{name: "12 两个停止同时来", do: func(l *lab) (int, string) {
			l.killBoth()
			one, two := l.later("stop", l.task), l.later("stop", l.task)
			code, out := one()
			if c, o := two(); c != 0 || o != out {
				l.fail("两个停止，一个退出 %d 说 %q，一个退出 %d 说 %q", code, out, c, o)
			}
			return code, out
		}},
		{name: "13 正开着任务的第一格", host: "rex", fresh: true, do: opening(`*"=false new"*`)},
		{name: "13 正开着任务，列着会话", host: "rex", fresh: true, do: opening(`*"=false ls "*`)},
		{name: "14 正在找回，新裁判列着会话", host: "rex", do: during(while(true, `*"=false ls "*`, find))},
		{name: "14 正在找回，列着格子", host: "rex", do: during(while(false, `*"block ls"*`, find))},
		{name: "14 正在找回，关着旧格", host: "rex", do: during(while(false, `*"block close"*`, find))},
		{name: "14 正在找回，开着新格", host: "rex", do: during(while(false, `*"=false split"*`, find))},
		{name: "14 host.lock 一直拿不到", host: "rex", left: 2, says: []string{"可能还有正在开的格子"}, do: func(l *lab) (int, string) {
			l.killBoth()
			release := l.flock(l.taskDir() + "/host.lock")
			defer release()
			return l.halt()
		}},
		{name: "15 规格坏了，裁判起不来", code: 4, alive: true, says: []string{"读取规格"}, do: func(l *lab) (int, string) {
			l.write(l.dir+"/好的规格", read(l.taskDir()+"/spec.json"))
			l.killBoth()
			broken(l)
			return l.halt()
		}, next: func(l *lab) { l.write(l.taskDir()+"/spec.json", read(l.dir+"/好的规格")) }},
		{name: "16 以前停住过，毛病修好了，父子都没了", do: func(l *lab) (int, string) {
			good := heldBy(l)
			l.write(l.taskDir()+"/spec.json", good)
			parent, _ := l.runs()
			l.kill(parent, born(parent))
			return l.halt()
		}},
		{name: "17 父进程活着、停住等人，毛病修好了", do: func(l *lab) (int, string) {
			good := heldBy(l)
			l.write(l.taskDir()+"/spec.json", good)
			return l.halt()
		}},
		{name: "18 父进程没了，裁判还握着锁", do: func(l *lab) (int, string) {
			parent, judge := l.runs()
			// Stop after the parent has actually disappeared. A stopped
			// process group becoming orphaned can resume on its own.
			jb := born(judge)
			l.write(l.home+"/kill.json", `{"role":"judge","name":"parent-gone","n":1,"do":"stop"}`)
			l.kill(parent, born(parent))
			l.poll("旧裁判停在父进程管道关闭之后", func() bool {
				var v victim
				k, e := unix.SysctlKinfoProc("kern.proc.pid", judge)
				return e == nil && k.Proc.P_starttime.Nano() == jb && k.Proc.P_stat == 4 && json.Unmarshal([]byte(read(l.home+"/stopped")), &v) == nil && v.Pid == judge && v.Born == jb
			})
			done := l.later("stop", l.task)
			l.poll("为停止起的那一份来过，拿不到锁", l.stopOnly)
			if born(judge) != jb {
				l.fail("暂停的旧裁判已退出")
			}
			l.ok(unix.Kill(judge, unix.SIGCONT))
			return done()
		}},
		{name: "19 裁判崩了，正隔着时间重起", do: func(l *lab) (int, string) {
			l.s3KillJudge()
			l.poll("父进程记下了", func() bool { return l.s3Failure().At != 0 })
			return l.halt()
		}},
		{name: "20 开发那格是接手来的", host: "rex", keep: true, left: 1, says: []string{"不是飞轮开的"}, do: odd(func(l *lab, h, p map[string]any) { p["Phase"], p["Block"] = "attached", "" })},
		{name: "20 开发那格的回执不明", host: "rex", told: true, left: 1, says: []string{"格号未确认"}, do: odd(func(l *lab, h, p map[string]any) {
			p["Phase"], p["Block"] = "unknown", ""
			delete(h["Blocks"].(map[string]any), "dev")
		})},
		{name: "20 开发那格的回执是空的", host: "rex", told: true, left: 1, says: []string{"格号未确认"}, do: odd(func(l *lab, h, p map[string]any) {
			p["Phase"], p["Block"] = "opening", ""
			delete(h["Blocks"].(map[string]any), "dev")
			l.write(l.taskDir()+"/panes/"+p["Gen"].(string)+"/receipt.json", "")
		})},
		{name: "20 飞轮实际在另一格", host: "rex", keep: true, left: 1, says: []string{"不是飞轮开的"}, do: dead(func(l *lab) {
			mine := l.ownPane(l.pane("dev").ID)
			pane(l, "run", func(h, p map[string]any) { h["Blocks"].(map[string]any)["run"] = mine })
		})},
		{name: "20 开发那格的回执只有半份", host: "rex", told: true, left: 1, says: []string{"格号未确认", "多出来的格子"}, do: odd(func(l *lab, h, p map[string]any) {
			p["Phase"], p["Block"] = "opening", ""
			delete(h["Blocks"].(map[string]any), "dev")
			path := l.taskDir() + "/panes/" + p["Gen"].(string) + "/receipt.json"
			all := read(path)
			l.write(path, all[:len(all)/2])
		})},
		{name: "21 停止投了没人办，Rex 先把飞轮那一格带回来", host: "rex", do: func(l *lab) (int, string) {
			l.saved()
			l.stopRex(false)
			l.poll("都没了", l.noRun)
			l.arm("ctl", "run", 1)
			l.ctl("stop")
			l.wasKilled()
			l.ok(os.Remove(l.home + "/kill.json"))
			l.startRex()
			l.poll("带回来的那一份办完了停止", l.stopDone)
			return l.halt()
		}},
		{name: "22 停妥了，关格以前全被杀了", host: "rex", do: func(l *lab) (int, string) {
			return l.killedClosing(`*"block ls"*`)
		}},
		{name: "22 关了一格，全被杀了", host: "rex", do: func(l *lab) (int, string) {
			run, _ := ids(l)
			return l.killedClosing(`*"block close"*` + run + `*`)
		}},
		{name: "23 在自己的客户端里敲", fresh: true, do: func(l *lab) (int, string) {
			flag := l.dir + "/敲"
			l.book("turn", rule{"when": "start 1", "linger": "一干着", "shell": []string{"/bin/sh", "-c", fmt.Sprintf(
				"while ! [ -e '%s' ]; do sleep 0.05; done; FW_HOME='%s' '%s' ctl stop %s", flag, l.home, l.fw, l.task)}})
			l.open()
			l.untilLog("客户端里有人等着敲", 1, ev("shell"))
			_, _, client := l.r5Old()
			l.write(flag, "")
			l.poll("停妥了", l.stopDone)
			if l.host == "rex" {
				l.poll("没人再按，两格也关了", func() bool { return len(l.blocks()) == 0 })
			}
			l.poll("客户端没了", client.gone)
			return l.halt()
		}},
		{name: "23 在自己的客户端里敲，飞轮那一格关不掉", host: "rex", fresh: true, left: 1, says: []string{"不干了"}, do: func(l *lab) (int, string) {
			flag := l.dir + "/敲"
			l.book("turn", rule{"when": "start 1", "linger": "一干着", "shell": []string{"/bin/sh", "-c", fmt.Sprintf(
				"while ! [ -e '%s' ]; do sleep 0.05; done; FW_HOME='%s' '%s' ctl stop %s", flag, l.home, l.fw, l.task)}})
			l.open()
			l.untilLog("客户端里有人等着敲", 1, ev("shell"))
			run, dev := ids(l)
			l.write(l.rexBin, `#!/bin/sh
case "$*" in *"block close"*`+run+`*) echo 不干了 >&2; exit 1 ;; esac
exec '`+rexApp+`' "$@"
`)
			l.write(flag, "")
			l.poll("停妥了，自己那一格关了", func() bool { return l.stopDone() && l.pane("dev") == nil })
			// 话只打在关掉的那一格里，现状里也要查得到
			l.poll("现状说得出剩了哪一格、为什么", func() bool {
				said := l.r5Panes()
				return strings.Contains(said, run) && strings.Contains(said, "不干了") && !strings.Contains(said, dev)
			})
			return l.halt()
		}},
		{name: "24 工作树整个没了", do: dead(func(l *lab) { l.poll("删掉工作树", func() bool { return os.RemoveAll(l.tree) == nil }) })},
		{name: "25 复制品", host: "none", code: 4, alive: true, says: []string{"复制品"}, do: func(l *lab) (int, string) {
			l.killBoth()
			first := l.home
			defer func() { l.home = first }()
			if out, err := exec.Command("cp", "-Rp", first, first+"-备份").CombinedOutput(); err != nil {
				l.fail("拷不出来：%v %s", err, out)
			}
			l.home = first + "-备份"
			return l.halt()
		}},
		{name: "25 停妥了、格子还在，在复制品里再停", host: "rex", keep: true, left: 2, code: 4, copy: true, says: []string{"复制品，原件在"}, do: func(l *lab) (int, string) {
			l.killBoth()
			real := read(l.rexBin)
			l.write(l.rexBin, "#!/bin/sh\necho 不干 >&2; exit 1\n")
			if code, out := l.ctl("stop"); code != 0 {
				l.fail("没摆成：停止退出 %d：%s", code, out)
			}
			l.write(l.rexBin, real)
			first := l.home
			defer func() { l.home = first }()
			if out, err := exec.Command("cp", "-Rp", first, first+"-备份").CombinedOutput(); err != nil {
				l.fail("拷不出来：%v %s", err, out)
			}
			l.home = first + "-备份"
			return l.halt()
		}, next: func(l *lab) { l.home += "-备份" }},
		// 评审没列的，自己想的
		{name: "41 停止和继续同时来，裁判不在", host: "none", do: func(l *lab) (int, string) {
			l.killBoth()
			one := l.later("stop", l.task)
			start := time.Now()
			two := l.later("resume", l.task)
			code, out := one()
			if c, said := two(); c == 0 || c == 5 || !strings.Contains(said, "已停止") && !strings.Contains(said, "正在停止") || time.Since(start) > 9*time.Second {
				l.fail("停妥了，那条继续 %v 后退出 %d：%s", time.Since(start), c, said)
			}
			if left, _ := filepath.Glob(l.taskDir() + "/in/*.json"); len(left) != 0 { // 旁边的 probe/ 是裁判答“好了没有”用的，不是请求
				l.fail("停妥了，还有没答的请求：%v", left)
			}
			return code, out
		}},
		{name: "42 流水最后一行只写了一半", do: dead(func(l *lab) {
			f, err := os.OpenFile(l.taskDir()+"/events.jsonl", os.O_APPEND|os.O_WRONLY, 0)
			l.ok(err)
			f.WriteString(`{"seq":`)
			l.ok(f.Close())
		})},
		{name: "43 state.json 坏了", do: dead(func(l *lab) { l.write(l.taskDir()+"/state.json", "{") })},
		{name: "44 failure.json 坏了", do: dead(func(l *lab) { l.write(l.taskDir()+"/failure.json", "{") })},
		{name: "45 run.json 坏了", do: dead(func(l *lab) { l.write(l.taskDir()+"/run.json", "{") })},
		{name: "46 停在信箱上", says: []string{"/.fw/mail/mailbox.json", "可以不管"}, do: func(l *lab) (int, string) {
			l.write(l.mail()+"mailbox.json", `"17979`)
			l.until("停在信箱上", func(s status) bool { return slices.Contains(s.Held, "mailbox") })
			return l.halt()
		}},
		{name: "47 按着暂停", do: func(l *lab) (int, string) { l.must("pause"); return l.halt() }},
		{name: "48 已经合并", fresh: true, do: func(l *lab) (int, string) {
			l.oneReturn()
			l.open()
			l.merge(expect{})
			return l.halt()
		}},
		{name: "49 排着读不懂的请求", do: dead(func(l *lab) { l.write(l.taskDir()+"/in/a.json", "{") })},
		{name: "26 两份编号都读得出，不一样", code: 1, alive: true, do: func(l *lab) (int, string) {
			l.killBoth()
			l.write(l.dir+"/好的登记", read(l.taskDir()+"/host.json"))
			l.spoilHost("Instance", "1-"+strings.Repeat("ab", 8))
			return l.halt()
		}, next: func(l *lab) { l.write(l.taskDir()+"/host.json", read(l.dir+"/好的登记")) }},
	}
}

func TestEveryWayToStop(t *testing.T) {
	t.Parallel()
	for _, w := range r5Ways() {
		for door, where := range map[string]string{"claude": "rex", "codex": "none"} {
			if w.host != "" {
				where = w.host
			}
			t.Run(w.name+"/"+door+"_"+where, func(t *testing.T) {
				if where == "rex" && host() != "rex" {
					t.Skip("没有 Rex，没跑")
				}
				t.Parallel()
				l := newLab(t, door, where)
				if where == "rex" {
					l.watchRex()
				}
				real := ""
				if where == "rex" {
					real = read(l.rexBin)
				}
				var client r5Who
				if !w.fresh {
					client = l.r5One()
				}
				code, out := w.do(l)
				if where == "rex" { // rex 换回好的，再看剩了什么
					l.write(l.rexBin, real)
				}
				if gone := w.fresh || client.gone(); code != w.code || gone == w.alive || l.stopDone() != (code == 0 || w.copy) {
					l.fail("按停止，退出 %d，客户端没了=%v，停妥了=%v：%s", code, gone, l.stopDone(), out)
				}
				l.poll("都退了", l.noRun)
				count := func(said string, blame bool) []block {
					if w.copy { // 拒绝的时候不说格子，只看一格都没动
						return l.blocks()
					}
					return l.r5Left(said, blame)
				}
				if !w.gone && (w.code == 0 || w.copy) {
					if left := count(out, w.blame); len(left) != w.left {
						l.fail("剩 %d 格，该是 %d：%+v。说的是：%s", len(left), w.left, left, out)
					}
				}
				for _, s := range w.says {
					if !strings.Contains(out, s) {
						l.fail("没说 %q：%s", s, out)
					}
				}
				over := func(said string, gone bool) { // 停妥了：话里不叫人做已经做不成的事；现状只说已停止，剩了哪几格也查得到
					if w.copy {
						return
					}
					for _, s := range []string{"找回", "重开", "ctl find", "ctl reopen", "ctl resume"} {
						if strings.Contains(said, s) {
							l.fail("已经停妥了，还叫人%s：%s", s, said)
						}
					}
					l.r5Over()
					if !gone {
						l.r5Left(l.r5Panes(), w.blame)
					}
				}
				if w.code == 0 {
					over(out, w.gone)
				}
				if w.next != nil {
					w.next(l)
				}
				again, more := l.halt()
				if (again != 0) != w.copy || !w.fresh && !client.gone() {
					l.fail("再按一次，退出 %d：%s", again, more)
				}
				var left []block
				if w.told {
					left = l.blocks()
					if said := l.r5Panes(); more != "" || said != "" {
						l.fail("看过了再按一次，还说：%s；现状还说：%s", more, said)
					}
				} else {
					left = count(more, false)
				}
				if (len(left) != 0) != (w.keep || w.told) || w.copy && len(left) != w.left {
					l.fail("再按一次以后剩 %d 格：%s", len(left), more)
				}
				over(more, w.told)
				l.poll("都退了", l.noRun)
				if l.stopOnly() {
					l.fail("只管停机的那一份还留着")
				}
				for _, b := range left {
					l.rex("block", "close", "-s", b.Session, b.ID)
				}
			})
		}
	}
}

// AH01 停机专用的那一份只办停止：停不成就答完、记下、退出，不留下来等，也不接找回。修好以后按找回，开得出飞轮那一格，再按一次照样成。
func TestFailedStopLeavesNoOneBehind(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		client := l.r5One()
		good := read(l.taskDir() + "/spec.json")
		l.write(l.taskDir()+"/spec.json", good[:len(good)/2])
		l.killBoth()
		for range 2 {
			before := l.stopFailed()
			code, out, took := l.r4Timed("stop")
			if code != 4 || !strings.Contains(out, "读取规格") || took > 9*time.Second || client.gone() {
				l.fail("规格坏了按停止，%v 后退出 %d，客户端没了=%v：%s", took, code, client.gone(), out)
			}
			if f := l.stopFailed(); f.At == before.At {
				l.fail("答的是以前那一回的失败，这一回没试：%+v", f)
			}
			l.poll("停不成，只管停机的那一份退了", func() bool { return !l.stopOnly() && l.noRun() })
		}
		l.write(l.taskDir()+"/spec.json", good)
		for range 2 {
			if code, out := l.ctl("find"); code != 0 {
				l.fail("修好了按找回，退出 %d：%s", code, out)
			}
			if l.stopOnly() || l.host == "rex" && l.pane("run") == nil {
				l.fail("找回以后飞轮不在自己那一格里，只管停机的还在=%v：%+v", l.stopOnly(), l.blocks())
			}
		}
		l.release("一干着")
		l.merge(expect{})
	})
}

// AH02 父进程活着、停住等人，毛病还没修好：按停止也真的试一回，答的是这一回的原因。
func TestStopTriesAgainEveryTime(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.r5One()
		good := read(l.taskDir() + "/spec.json")
		l.write(l.taskDir()+"/spec.json", good[:len(good)/2])
		l.s3KillJudge()
		l.poll("连着失败三次、停了重启", func() bool { return l.s3Failure().Held })
		for range 2 {
			before, last := read(l.taskDir()+"/failure.json"), l.stopFailed()
			code, out, took := l.r4Timed("stop")
			if code != 4 || !strings.Contains(out, "读取规格") || took > 9*time.Second {
				l.fail("毛病还在，按停止，%v 后退出 %d：%s", took, code, out)
			}
			if f := l.stopFailed(); f.At == last.At {
				l.fail("没有真的再试一回：原来 %+v，现在 %+v", last, f)
			}
			l.stillHeld(before)
		}
		l.write(l.taskDir()+"/spec.json", good)
		l.must("stop")
		l.poll("都退了", l.noRun)
		l.settled()
	})
}

// AH07 登记里的地址是旧程序写的样子，用不了：说清是旧程序开的、停掉重开，不说“写的是甲、登记的是甲”。停照样停得掉。
func TestOldAddressInTheRegistration(t *testing.T) {
	r4Doors(t, host(), func(t *testing.T, l *lab) {
		if l.host != "rex" {
			t.Skip("没有 Rex，没跑")
		}
		l.watchRex()
		l.r5One()
		l.killBoth()
		l.spoilHost("Server", l.socket())
		if code, out := l.ctl("find"); code == 0 || !strings.Contains(out, "旧程序") || strings.Contains(out, "panic") {
			l.fail("登记里是旧写法的地址，按找回，退出 %d：%s", code, out)
		}
		code, out := l.ctl("stop")
		if left := l.r5Left(out, false); code != 0 || len(left) != 2 {
			l.fail("按停止，退出 %d，剩 %d 格：%s", code, len(left), out)
		}
		l.poll("都退了", l.noRun)
	})
}

// stillHeld 按过停止，没停成：还是停住等人，故障记录一个字没动。
func (l *lab) stillHeld(before string) {
	l.Helper()
	if now := read(l.taskDir() + "/failure.json"); now != before || !l.s3Failure().Held {
		l.fail("按停止动了故障记录：\n原来 %s\n现在 %s", before, now)
	}
}

// 停住等人时按停止，重起的裁判起得来，可是有一组收不动：只办停止，不接着干活、不敲门、不起检查；没停成，还是停住等人。
func TestStopWhileHeldDoesNothingElse(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		unkillable := l.useStubborn()
		l.book("check", rule{"when": "", "hold": "查着"})
		l.open()
		l.untilLog("正查着", 1, holding("查着"))
		g := l.find1(ev("job"))
		unkillable("refused", g) // 先摆上：裁判一死，父进程就去收它
		good := read(l.taskDir() + "/spec.json")
		l.write(l.taskDir()+"/spec.json", good[:len(good)/2])
		l.s3KillJudge()
		// 停住以后父进程还会再收一遍，收不动的补记进去。等它记完再拍，后来再变就是停止改的
		l.poll("连着失败三次、停了重启，收不动的也记下了", func() bool { f := l.s3Failure(); return f.Held && strings.Contains(f.Reason, "重启前清理失败") })
		l.write(l.taskDir()+"/spec.json", good)
		before := read(l.taskDir() + "/failure.json")
		count := func() (n int) {
			for _, e := range l.log() {
				if slices.Contains([]string{"job", "turn", "knocked", "queue", "open"}, e.Ev) {
					n++
				}
			}
			return n
		}
		did := count()
		for range 2 {
			code, out, _ := l.r4Timed("stop")
			if code != 4 || !strings.Contains(out, strconv.Itoa(g.Pgid)) {
				l.fail("第 %d 组收不动，按停止退出 %d：%s", g.Pgid, code, out)
			}
			l.stillHeld(before)
			if n := count(); n != did {
				l.fail("只该办停止，却多做了 %d 件别的", n-did)
			}
		}
		l.ok(os.Remove(l.home + "/unkillable"))
		l.must("stop")
		l.poll("这一组收干净了、都退了", func() bool { return len(remains(g)) == 0 && l.noRun() })
		l.settled()
	})
}
