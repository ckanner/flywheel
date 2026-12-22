package e2e

import (
	"encoding/json"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// anotherTree 换到另一棵工作树、另一本流水：接下来开的是另一件事，任务名不变。
func (l *lab) anotherTree() {
	l.Helper()
	// 单独一层：假客户端认“同一个工作树里有两个能写的”，靠的是上一层目录里的锁，两件事不能共用
	l.tree, l.dev = l.dir+"/another/tree", l.dir+"/another/dev"
	l.ok(os.MkdirAll(l.tree, 0o700))
	l.ok(os.MkdirAll(l.dev+"/go", 0o700))
	l.write(l.tree+"/code.txt", "开工")
	for _, a := range [][]string{{"init", "-q", "-b", "main"}, {"add", "."}, {"-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-qm", "start"}} {
		c := exec.Command("git", a...)
		c.Dir = l.tree
		out, err := c.CombinedOutput()
		if err != nil {
			l.Fatalf("git %v: %v\n%s", a, err, out)
		}
	}
	l.spec["tree"] = l.tree
	l.spec["dev"] = map[string]any{"door": l.door, "command": []string{built.fake, "client", "--lab", l.dev, "--door", l.door}}
	for _, kind := range []string{"check", "review", "verify", "appeal"} {
		l.spec[kind] = []string{built.fake, "job", kind, "--lab", l.dev}
	}
}

// 没按停止就把任务目录删了，马上又开了同名的另一件（第五轮分段评审 S01）。认的是当初打开的那个目录，不是这个路径名：
// 旧的裁判和父进程醒来，看到路径还在，也要认出不是自己那一件，自己走，一个字都不写进新的一件；
// 旧守护退出时不动新守护的登记；新的一件从头走到交付，流水从 1 起连续，客户端没被人收掉。
// 旧的父子先停住，新的一件跑起来以后才放开：先后是摆定的，不靠赶上。
func TestSameNameAfterRemovalIsAnotherTask(t *testing.T) {
	for what, judgeDies := range map[string]bool{"旧的父子都在": false, "旧裁判没了、父进程要重起": true} {
		t.Run(what, func(t *testing.T) {
			r4Doors(t, "none", func(t *testing.T, l *lab) {
				type who struct {
					Pid  int   `json:"pid"`
					Born int64 `json:"born"`
				}
				dir := l.home + "/tasks/" + l.task
				readGuard := func() (w who) { json.Unmarshal([]byte(read(dir+"/dev-guard.json")), &w); return }
				l.book("turn", rule{"when": "start 1", "hold": "第一件干着"})
				l.open()
				l.untilLog("第一件在干", 1, holding("第一件干着"))
				parent, judge := l.runs()
				old := []who{{parent, born(parent)}, {judge, born(judge)}, {l.clientPid(), born(l.clientPid())}, readGuard()}
				for _, p := range old {
					if p.Pid <= 0 || p.Born == 0 || born(p.Pid) != p.Born {
						l.fail("没摆成：第一件的父、裁判、客户端、守护该都在：%+v", old)
					}
				}
				gone := func(p who) bool { return born(p.Pid) != p.Born }
				l.Cleanup(func() { // 流水换了一本，收场认不出第一件的人：自己按号和出生时间收
					for _, p := range old {
						if !gone(p) {
							unix.Kill(p.Pid, unix.SIGKILL)
						}
					}
				})
				l.ok(unix.Kill(parent, unix.SIGSTOP))
				l.ok(unix.Kill(judge, unix.SIGSTOP))
				l.poll("任务目录删掉", func() bool { return os.RemoveAll(dir) == nil })

				l.anotherTree()
				l.oneReturn()
				l.open()
				l.untilLog("新的一件的客户端开了", 1, ev("open"))
				guard := readGuard()
				if judgeDies {
					l.kill(judge, old[1].Born)
				} else {
					l.ok(unix.Kill(judge, unix.SIGCONT))
				}
				l.ok(unix.Kill(parent, unix.SIGCONT))
				for end := time.Now().Add(10 * time.Second); !gone(old[0]) || !gone(old[1]); time.Sleep(20 * time.Millisecond) {
					if time.Now().After(end) {
						l.fail("任务目录换了一个，十秒了，旧的父进程走了=%v，旧裁判走了=%v", gone(old[0]), gone(old[1]))
					}
				}
				if judgeDies { // 旧父进程不许又起一个裁判来
					for _, p := range l.procs() {
						if p.Parent == parent {
							l.fail("旧父进程走了，还留下它起的 %+v", p)
						}
					}
				}
				if !gone(old[2]) {
					l.kill(old[2].Pid, old[2].Born)
				}
				l.poll("旧守护跟着走", func() bool { return gone(old[3]) })
				if now := readGuard(); guard.Pid <= 0 || now != guard {
					l.fail("旧守护退出，新守护的登记从 %+v 成了 %+v", guard, now)
				}

				l.merge(expect{})
				var seqs []int
				for line := range strings.Lines(read(dir + "/events.jsonl")) {
					var e struct{ Seq int }
					l.ok(json.Unmarshal([]byte(line), &e))
					seqs = append(seqs, e.Seq)
				}
				for i, n := range seqs {
					if n != i+1 {
						l.fail("新的一件的流水不连续：%v", seqs)
					}
				}
				if opens := l.count(ev("open")); opens != 1 || slices.Contains(l.state().Held, "startup") {
					l.fail("新的一件的客户端开了 %d 次，该一次；停着 %v", opens, l.state().Held)
				}
			})
		})
	}
}
