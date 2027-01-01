package e2e

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

// 飞轮那一格起来，拿自己的格号和这一次开格的回执比，不问 Rex“我在不在”。

// 开格的命令真的做了，回执却扣着不交，直到格子里的程序已经等在回执上；飞轮、开发两格都这样来一回。照样开得成，一路走到合并。
func TestPaneWaitsForItsReceipt(t *testing.T) {
	r4Doors(t, host(), func(t *testing.T, l *lab) {
		if l.host != "rex" {
			t.Skip("没有 Rex，没跑")
		}
		l.rexBin = l.dir + "/rex"
		l.write(l.rexBin, fmt.Sprintf(`#!/bin/sh
case "$2" in new|split|window)
	out=$('%s' "$@") || exit $?
	mkdir '%[2]s/扣着1' 2>/dev/null && n=1 || { mkdir '%[2]s/扣着2' 2>/dev/null && n=2; }
	while [ -n "$n" ] && ! [ -e "%[2]s/交$n" ]; do sleep 0.05; done
	printf '%%s\n' "$out"
	exit 0 ;;
esac
exec '%[1]s' "$@"
`, rexApp, l.dir))
		l.ok(os.Chmod(l.rexBin, 0o700))
		l.oneReturn()
		l.writeSpec(l.dir + "/spec.json")
		opened := l.later("open", l.task, l.dir+"/spec.json")
		for n, role := range []string{"run", "seat"} {
			l.poll(role+" 那一格等在自己的回执上", func() bool {
				for _, p := range l.procs() {
					if f := strings.Fields(p.Args); strings.HasPrefix(p.Args, l.fw+" "+role+" ") && waitsAt(p.Pid, l.taskDir()+"/panes/"+f[len(f)-1]+"/receipt.json") {
						return true
					}
				}
				return false
			})
			l.write(fmt.Sprintf("%s/交%d", l.dir, n+1), "")
		}
		if code, out := opened(); code != 0 {
			l.fail("开不了，退出 %d：%s", code, out)
		}
		l.merge(expect{})
	})
}

// Rex 重启，把飞轮那一格带回来，这时问它什么都答不上来，或者答一份空名单：父进程照样起得来，不因为它不答就说过期。
// Rex 好了以后接着干。
func TestPaneNeedsNoAnswerFromRex(t *testing.T) {
	for what, how := range map[string]string{
		"连不上":    `echo '连不上那个服务' >&2; exit 1`,
		"答了一半":   `printf '{"sessions":[{"sess'; exit 0`,
		"说一个都没有": `echo '{"sessions":[]}'; exit 0`,
		"一直不答话":  `exec sleep 60`,
	} {
		t.Run(what, func(t *testing.T) {
			r4Doors(t, host(), func(t *testing.T, l *lab) {
				if l.host != "rex" {
					t.Skip("没有 Rex，没跑")
				}
				l.rexBin = l.dir + "/rex"
				deaf := l.dir + "/deaf"
				l.write(l.rexBin, "#!/bin/sh\nif [ -e '"+deaf+"' ]; then "+how+"; fi\nexec '"+rexApp+"' \"$@\"\n")
				l.ok(os.Chmod(l.rexBin, 0o700))
				l.oneReturn()
				l.open()
				l.untilWait("deliver")
				run := l.pane("run")
				l.stopRex(false)
				l.poll("都没了", l.noRun)
				l.write(deaf, "")
				l.startRex()
				l.poll("父进程起来了", func() bool { p, _ := l.runs(); return p != 0 })
				screen, _ := l.tryRex("capture", "-s", run.Session, "-b", run.ID)
				if strings.Contains(string(screen), "过期") {
					l.fail("Rex 答不上来，就说自己过期了：%s", screen)
				}
				l.ok(os.Remove(deaf))
				if code, out := l.ctl("find"); code != 0 {
					l.fail("Rex 好了以后按找回，退出 %d：%s", code, out)
				}
				// Rex 明说一格都没有，带回来的裁判要是正好看了一眼，就该当成你关的、停下来等你：两种都对，走不走得到合并看它看没看。只验停得掉
				if what == "说一个都没有" {
					l.must("stop")
					l.poll("都退了", l.noRun)
					l.settled()
					return
				}
				l.merge(expect{})
			})
		})
	}
}

// heldReceipt 摆好一件在交付页上等着的事，Rex 重启把飞轮那一格带回来，它正等着回执的锁。ms 是等 Rex 的期限。
func (l *lab) heldReceipt(ms int) (run *block, screen func() string, release func()) {
	l.Helper()
	l.oneReturn()
	l.spec["ms"] = map[string]int{"poll": 50, "grace": 500, "lost": 700, "hook": 5000, "rex": ms}
	l.open()
	l.untilWait("deliver")
	run = l.pane("run")
	l.stopRex(false)
	l.poll("都没了", l.noRun)
	receipt := l.taskDir() + "/panes/" + l.r5Pane("run") + "/receipt.json"
	if read(receipt) == "" {
		l.fail("没摆成：没有回执 %s", receipt)
	}
	release = l.flock(receipt)
	l.startRex()
	l.poll("那一格正等着回执", func() bool { p, _ := l.runs(); return p != 0 && waitsAt(p, receipt) })
	return run, func() string {
		b, _ := l.tryRex("capture", "-s", run.Session, "-b", run.ID)
		return strings.ReplaceAll(string(b), "\n", "")
	}, release
}

// 正等着回执，这件事停妥了，格子却关不掉；回执这时才落定。不许起来，什么都不写。
func TestPaneWaitingWhenTheTaskStops(t *testing.T) {
	r4Doors(t, host(), func(t *testing.T, l *lab) {
		if l.host != "rex" {
			t.Skip("没有 Rex，没跑")
		}
		run, screen, release := l.heldReceipt(30000)
		if code, out := l.ctl("stop"); code != 0 || !strings.Contains(out, run.ID) {
			l.fail("停止，退出 %d，没说清飞轮那一格 %s 关不掉：%s", code, run.ID, out)
		}
		before := r5Files(l, l.taskDir())
		release()
		l.poll("那一格说已经停了", func() bool { return strings.Contains(screen(), "已停止") })
		l.poll("都退了", l.noRun)
		if after := r5Files(l, l.taskDir()); after != before {
			l.fail("停妥了的事，等到回执又动了任务目录：\n原来\n%s现在\n%s", before, after)
		}
		l.settled()
		l.noPane()
	})
}

// 回执一直不落定：到期限就不等了，说清等的是哪一份，什么都不写；落定以后按找回接得上。
func TestPaneSaysWhichReceiptItWaitedFor(t *testing.T) {
	r4Doors(t, host(), func(t *testing.T, l *lab) {
		if l.host != "rex" {
			t.Skip("没有 Rex，没跑")
		}
		_, screen, release := l.heldReceipt(2000)
		before := r5Files(l, l.taskDir())
		l.poll("不等了", l.noRun)
		if s := screen(); !strings.Contains(s, "receipt.json") || strings.Contains(s, "panic") {
			l.fail("没说清等的是哪一份回执：%s", s)
		}
		if after := r5Files(l, l.taskDir()); after != before {
			l.fail("没起来，却写了东西：\n原来\n%s现在\n%s", before, after)
		}
		release()
		l.must("find")
		l.merge(expect{})
	})
}
