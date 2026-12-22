package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// 认得出“同名的另一件”，不能反过来把自己这一件认错。机器重启以后，Rex 照原来的环境把飞轮那一格开回来；
// 数据目录也可能整个挪过盘、从备份里拷回来。盘号、文件号都会变，事还是那一件：照样接着干，
// 客户端的私有目录也还是原来那一个，对话找得回来。
func TestMovedTaskIsTheSameTask(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		dir := l.home + "/tasks/" + l.task
		l.book("turn", rule{"when": "start 1", "code": "甲", "hold": "干着"}, rule{"when": "fix 意见1", "code": "乙"})
		l.book("review", rule{"when": "甲|", "open": []string{"意见1"}})
		l.open()
		l.untilLog("在干", 1, holding("干着"))
		parent, _ := l.runs()
		out, err := exec.Command("ps", "-E", "-ww", "-o", "command=", "-p", strconv.Itoa(parent)).Output()
		l.ok(err)
		var kept []string // 那一格开的时候带的，重启以后原样再带一遍
		for _, s := range strings.Fields(string(out)) {
			if strings.HasPrefix(s, "FW_") && strings.Contains(s, "=") {
				kept = append(kept, s)
			}
		}
		if !slices.Contains(kept, "FW_HOME="+l.home) {
			l.fail("没摆成：读不出飞轮那一格的环境：%q", kept)
		}
		private := func() (dirs []string) {
			all, _ := filepath.Glob(dir + "/dev-1*/hooks.json")
			return all
		}
		before := private()

		client := l.clientPid()
		clientBorn := born(client)
		l.killBoth()
		l.kill(client, clientBorn)
		l.poll("这一件的进程都退了", func() bool { return len(l.procs()) == 0 })
		if out, err := exec.Command("cp", "-Rp", dir, dir+".copy").CombinedOutput(); err != nil {
			l.fail("拷不出来：%v\n%s", err, out)
		}
		l.ok(os.RemoveAll(dir))
		l.ok(os.Rename(dir+".copy", dir))

		c := exec.Command(l.fw, "run", l.task)
		c.Env = append(l.env(), kept...)
		log, err := os.Create(l.dir + "/restored.out")
		l.ok(err)
		defer log.Close()
		c.Stdout, c.Stderr = log, log
		l.ok(c.Start())
		left := make(chan error, 1)
		go func() { left <- c.Wait() }()
		l.release("干着")
		for end := time.Now().Add(20 * time.Second); l.count(ev("open")) < 2; time.Sleep(20 * time.Millisecond) {
			select {
			case err := <-left:
				l.fail("还是那一件，原来那一格开回来却不干了（%v）：%s", err, read(l.dir+"/restored.out"))
			default:
			}
			if time.Now().After(end) {
				l.fail("二十秒了，客户端还没开回来：%s", read(l.dir+"/restored.out"))
			}
		}
		l.merge(expect{})
		if after := private(); len(before) != 1 || !slices.Equal(before, after) {
			l.fail("客户端的私有目录换了地方，对话找不回来：原来 %v，现在 %v", before, after)
		}
	})
}

// 一时问不出任务目录在不在（盘卡了一下、权限闪了一下），不等于没了：父进程、裁判都不许崩，也不许走。
func TestUnreadableTaskDirIsNotGone(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "code": "乙", "hold": "干着"})
		l.open()
		l.untilLog("在干", 1, holding("干着"))
		parent, judge := l.runs()
		pb, jb := born(parent), born(judge)
		tasks := l.home + "/tasks"
		l.Cleanup(func() { os.Chmod(tasks, 0o700) })
		l.ok(os.Chmod(tasks, 0))
		time.Sleep(500 * time.Millisecond) // 父进程每 100 毫秒看一眼：够它看好几回
		l.ok(os.Chmod(tasks, 0o700))
		time.Sleep(300 * time.Millisecond)
		if born(parent) != pb || born(judge) != jb {
			l.fail("只是半秒查不清，父进程还在=%v，裁判还在=%v", born(parent) == pb, born(judge) == jb)
		}
		l.release("干着")
		l.merge(expect{})
	})
}

// 任务目录里的信箱编号没了、坏了：不许再往下干，可是照样停得掉、看得到现状，说得出是哪个文件。
// 停止是使用者最后的办法，不能因为一个文件坏了就用不了。
func TestBrokenTaskNumberCanStillBeStopped(t *testing.T) {
	gone := os.Remove
	broken := func(path string) error { return os.WriteFile(path, []byte("{半截"), 0o600) }
	for what, c := range map[string]struct {
		spoil func(path string) error
		dead  bool
	}{"没了": {gone, false}, "坏了": {broken, false}, "没了、裁判父子也没了": {gone, true}, "坏了、裁判父子也没了": {broken, true}} {
		t.Run(what, func(t *testing.T) {
			r4Doors(t, "none", func(t *testing.T, l *lab) {
				path := l.home + "/tasks/" + l.task + "/mailbox.json"
				l.book("turn", rule{"when": "start 1", "hold": "干着"})
				l.open()
				l.untilLog("在干", 1, holding("干着"))
				parent, judge := l.runs()
				client := l.clientPid()
				pb, jb, cb := born(parent), born(judge), born(client)
				if c.dead {
					l.killBoth()
				}
				l.ok(c.spoil(path))
				if code, out := l.ctl("state"); code != 0 || !strings.Contains(out, `"seq"`) {
					l.fail("看现状：退出 %d：%s", code, out)
				}
				code, out := l.ctl("stop")
				if born(client) == cb {
					l.fail("按了停止，客户端还活着（退出 %d）：%s", code, out)
				}
				if code != 0 && !strings.Contains(out, "mailbox.json") {
					l.fail("停止退出 %d，没说是哪个文件：%s", code, out)
				}
				if code == 0 {
					l.poll("停了以后都退了", func() bool { return born(parent) != pb && born(judge) != jb && len(l.procs()) == 0 })
				}
			})
		})
	}
}
