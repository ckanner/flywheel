package e2e

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// S01 那一批的评审（第五轮第四次分段评审 U01–U06、U09）：认一件事，编号和目录两样都要对，缺一样都不是同一件。

type r5Who struct {
	Pid  int   `json:"pid"`
	Born int64 `json:"born"`
}

func (w r5Who) gone() bool { return born(w.Pid) != w.Born }

// r5Old 记下正在跑的这一件的父、裁判、客户端。目录一没，收场就认不出它们了，所以收场时自己按号和出生时间收。
func (l *lab) r5Old() (parent, judge, client r5Who) {
	l.Helper()
	p, j := l.runs()
	c := l.clientPid()
	parent, judge, client = r5Who{p, born(p)}, r5Who{j, born(j)}, r5Who{c, born(c)}
	for _, w := range []r5Who{parent, judge, client} {
		if w.Pid <= 0 || w.Born == 0 {
			l.fail("没摆成：父、裁判、客户端该都在：%v %v %v", parent, judge, client)
		}
	}
	l.Cleanup(func() {
		for _, w := range []r5Who{parent, judge, client} {
			if !w.gone() {
				unix.Kill(w.Pid, unix.SIGKILL)
			}
		}
	})
	return
}

func (l *lab) taskDir() string { return l.home + "/tasks/" + l.task }

// U01 任务目录没删干净，或者只是被清空，又在原处开了同名的另一件：目录的文件号没变，里面已经是另一件事。
// 开的时候可以拒绝，但要说清是哪个目录，照着清掉以后就开得了。不管哪一种，旧的父子都要走，新的一件从头到尾没人插手。
func TestEmptiedTaskDirIsAnotherTask(t *testing.T) {
	empty := func(l *lab, dir string, keep string) {
		all, err := os.ReadDir(dir)
		l.ok(err)
		for _, e := range all {
			if e.Name() != keep {
				l.poll("清掉 "+e.Name(), func() bool { return os.RemoveAll(dir+"/"+e.Name()) == nil })
			}
		}
	}
	for what, c := range map[string]struct {
		frozen bool // 旧的父子先停住，新的一件跑起来再放开：先后摆定
		clear  func(l *lab, dir string, parent, judge r5Who)
	}{
		"清空了马上再开": {true, func(l *lab, dir string, _, _ r5Who) { empty(l, dir, "") }},
		"没删干净就再开": {true, func(l *lab, dir string, _, _ r5Who) { empty(l, dir, "state.json") }},
		"清空了过几秒再开": {false, func(l *lab, dir string, parent, judge r5Who) {
			empty(l, dir, "")
			for end := time.Now().Add(8 * time.Second); time.Now().Before(end) && !(parent.gone() && judge.gone()); {
				time.Sleep(50 * time.Millisecond)
			}
		}},
		"只删一次，成不成都再开": {false, func(l *lab, dir string, _, _ r5Who) { os.RemoveAll(dir) }},
	} {
		t.Run(what, func(t *testing.T) {
			r4Doors(t, "none", func(t *testing.T, l *lab) {
				dir := l.taskDir()
				l.spec["ms"] = map[string]int{"poll": 50, "grace": 500, "lost": 700, "hook": 5000}
				l.book("turn", rule{"when": "start 1", "hold": "第一件干着"})
				l.open()
				l.untilLog("第一件在干", 1, holding("第一件干着"))
				parent, judge, client := l.r5Old()
				if c.frozen {
					l.ok(unix.Kill(parent.Pid, unix.SIGSTOP))
					l.ok(unix.Kill(judge.Pid, unix.SIGSTOP))
				}
				c.clear(l, dir, parent, judge)

				l.anotherTree()
				l.oneReturn()
				l.writeSpec(l.dir + "/spec.json")
				code, out := l.ctl("open", l.dir+"/spec.json")
				thaw := func() {
					if c.frozen {
						l.ok(unix.Kill(judge.Pid, unix.SIGCONT))
						l.ok(unix.Kill(parent.Pid, unix.SIGCONT))
					}
				}
				left := func() {
					for end := time.Now().Add(10 * time.Second); !parent.gone() || !judge.gone(); time.Sleep(20 * time.Millisecond) {
						if time.Now().After(end) {
							l.fail("目录里已经不是它那一件，十秒了，旧的父进程走了=%v，旧裁判走了=%v", parent.gone(), judge.gone())
						}
					}
				}
				if code != 0 {
					if !strings.Contains(out, dir) {
						l.fail("不让在用过的目录里开，退出 %d，没说是哪个目录：%s", code, out)
					}
					thaw()
					left()
					l.poll("照它说的清掉", func() bool { return os.RemoveAll(dir) == nil })
					l.open()
				} else {
					l.untilLog("新的一件的客户端开了", 1, ev("open"))
					thaw()
					left()
				}
				if !client.gone() {
					l.kill(client.Pid, client.Born)
				}

				l.merge(expect{})
				if b := read(dir + "/failure.json"); b != "" {
					var f struct{ Count int }
					if l.ok(json.Unmarshal([]byte(b), &f)); f.Count != 0 {
						l.fail("新的一件没崩过，却记着别人的失败：%s", b)
					}
				}
				n := 0
				for line := range strings.Lines(read(dir + "/events.jsonl")) {
					var e struct{ Seq int }
					l.ok(json.Unmarshal([]byte(line), &e))
					if n++; e.Seq != n {
						l.fail("新的一件的流水不连续：第 %d 行是 %d", n, e.Seq)
					}
				}
				if opens := l.count(ev("open")); opens != 1 {
					l.fail("新的一件的客户端开了 %d 次，该一次", opens)
				}
			})
		})
	}
}

// U01 目录里有别人的东西，不拿来开任务，也不动它们。
func TestOpenRefusesUsedDir(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		dir := l.taskDir()
		l.ok(os.MkdirAll(dir+"/rounds/1", 0o700))
		l.write(dir+"/rounds/1/keep.txt", "以前的")
		before := r5Files(l, dir)
		l.oneReturn()
		l.writeSpec(l.dir + "/spec.json")
		code, out := l.ctl("open", l.dir+"/spec.json")
		if code == 0 || !strings.Contains(out, dir) {
			l.fail("目录里已有别的东西，照样开（退出 %d），或者没说是哪个目录：%s", code, out)
		}
		if after := r5Files(l, dir); after != before {
			l.fail("没开成，却动了里面的东西：\n原来\n%s现在\n%s", before, after)
		}
		l.ok(os.RemoveAll(dir))
		l.open()
		l.merge(expect{})
	})
}

// r5Files 目录里有什么、每个文件写着什么、什么时候改的。
func r5Files(l *lab, dir string) string {
	l.Helper()
	var all strings.Builder
	l.ok(filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		fmt.Fprintf(&all, "%s %v %d %d\n", strings.TrimPrefix(path, dir), info.Mode(), info.Size(), info.ModTime().UnixNano())
		if d.Type().IsRegular() {
			fmt.Fprintf(&all, "  %q\n", read(path))
		}
		return nil
	}))
	return all.String()
}

// U09 上一件起的进程，等目录换成新的一件以后才开始执行：带着的编号不是这一件的，走掉，一个字都不写。
// 新的一件的父子和检查都停住不动，目录里只要有变化，就是它们写的。
func TestLateProcessOfOldTaskWritesNothing(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "code": "乙", "hold": "干着"})
		l.open()
		l.untilLog("在干", 1, holding("干着"))
		parent, judge, _ := l.r5Old()
		time.Sleep(300 * time.Millisecond) // 开始那一轮的钩子写完
		l.ok(unix.Kill(parent.Pid, unix.SIGSTOP))
		l.ok(unix.Kill(judge.Pid, unix.SIGSTOP))
		var run struct{ Gen, JudgeGen string }
		l.ok(json.Unmarshal([]byte(read(l.taskDir()+"/run.json")), &run))
		gen := ""
		for _, d := range r5Dirs(l.taskDir() + "/panes") {
			gen = d
		}
		before := r5Files(l, l.taskDir())
		for what, args := range map[string][]string{
			"父进程": {"run", l.task}, "裁判": {"judge", l.task, fmt.Sprint(os.Getpid()), run.JudgeGen, run.Gen},
			"座位": {"seat", l.task, "dev", "1"}, "守护": {"guard", l.task, "dev"}, "检查的组长": {"job", l.task, "leader", "x"},
			"叫醒": {"--wake", l.task, gen}, "一轮停下的钩子": {"hook", l.door, "stop"}, "一轮开始的钩子": {"hook", l.door, "start"},
		} {
			c := exec.Command(l.fw, args...)
			c.Env = append(l.env(), "FW_TASK_ROOT=1-以前那一件", "FW_TASK="+l.task, "FW_SEAT=dev", "FW_LAUNCH=1", "FW_PID="+fmt.Sprint(l.clientPid()), "FW_PANE_GEN="+gen)
			c.Dir = l.dir
			c.Stdin = strings.NewReader(`{"session_id":"s","transcript_path":"/x","turn_id":"t9","prompt_id":"t9","prompt":"别人的"}`)
			done := make(chan []byte, 1)
			l.ok(func() error {
				go func() { out, _ := c.CombinedOutput(); done <- out }()
				return nil
			}())
			select {
			case out := <-done:
				if args[0] != "hook" && c.ProcessState.ExitCode() == 0 {
					l.fail("带着以前那一件的编号起的%s，说是办好了：%s", what, out)
				}
			case <-time.After(10 * time.Second):
				c.Process.Kill()
				l.fail("带着以前那一件的编号起的%s，十秒没走", what)
			}
			if after := r5Files(l, l.taskDir()); after != before {
				l.fail("带着以前那一件的编号起的%s，写进了这一件：\n原来\n%s现在\n%s", what, before, after)
			}
		}
		l.ok(unix.Kill(judge.Pid, unix.SIGCONT))
		l.ok(unix.Kill(parent.Pid, unix.SIGCONT))
		l.release("干着")
		l.merge(expect{})
	})
}

func r5Dirs(dir string) (names []string) {
	all, _ := os.ReadDir(dir)
	for _, e := range all {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	return
}

// U02 没按停止就删了任务目录，用同一棵工作树再开一件：信箱写着的那一件在这台机器上已经没有了。
// 旧客户端也没了，直接接过来；旧客户端还开着，说清是谁、怎么办，照着关掉以后按继续就走。
func TestReopenOnTreeOfRemovedTask(t *testing.T) {
	for what, clientStays := range map[string]bool{"旧客户端也没了": false, "旧客户端还开着": true} {
		t.Run(what, func(t *testing.T) {
			r4Doors(t, "none", func(t *testing.T, l *lab) {
				l.book("turn", rule{"when": "start 1", "times": 1, "hold": "第一件干着"}, rule{"when": "start 1", "code": "乙"})
				l.open()
				l.untilLog("第一件在干", 1, holding("第一件干着"))
				parent, judge, client := l.r5Old()
				l.poll("任务目录删掉", func() bool { return os.RemoveAll(l.taskDir()) == nil })
				l.poll("旧的父子自己走了", func() bool { return parent.gone() && judge.gone() })
				if !clientStays {
					l.kill(client.Pid, client.Born)
				}
				l.open()
				if clientStays {
					s := l.until("停下来说信箱的事", func(s status) bool { return s.NeedsYou })
					if _, all := l.ctl("state"); !strings.Contains(s.Line+all, fmt.Sprint(client.Pid)) {
						l.fail("旧客户端（进程 %d）还占着信箱，没说是谁：%q", client.Pid, s.Line)
					}
					if client.gone() {
						l.fail("没问过就把别人的客户端收了")
					}
					l.kill(client.Pid, client.Born)
					l.must("resume")
				}
				l.untilWait("deliver")
				l.settled()
			})
		})
	}
}

// U02 的另一面：信箱写着的那一件还在，就不许接，哪怕它的飞轮没在跑。
func TestTreeOfLivingTaskIsNotTaken(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "code": "乙", "hold": "干着"})
		l.open()
		l.untilLog("在干", 1, holding("干着"))
		_, _, client := l.r5Old()
		owner := read(l.tree + "/.fw/mailbox.json")
		l.killBoth()
		l.task = "T2"
		l.open()
		l.until("第二件停下来说信箱的事", func(s status) bool { return s.NeedsYou })
		if now := read(l.tree + "/.fw/mailbox.json"); now != owner || client.gone() {
			l.fail("第一件还在，信箱从 %s 成了 %s，它的客户端没了=%v", owner, now, client.gone())
		}
		l.must("stop")
		if now := read(l.tree + "/.fw/mailbox.json"); now != owner || client.gone() {
			l.fail("停第二件，第一件的信箱从 %s 成了 %s，它的客户端没了=%v", owner, now, client.gone())
		}
		l.task = "T1"
		l.must("find")
		l.release("干着")
		l.merge(expect{})
	})
}

// 那一件在另一个 FW_HOME 里，也是还在：飞轮和客户端都关着，信箱照样是它的。拒绝的时候要说得出在哪儿。
func TestTreeOfTaskInAnotherHomeIsNotTaken(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "code": "乙", "hold": "干着"})
		l.open()
		l.untilLog("在干", 1, holding("干着"))
		_, _, client := l.r5Old()
		owner := read(l.tree + "/.fw/mailbox.json")
		l.killBoth()
		l.kill(client.Pid, client.Born)
		old := l.home
		l.home = old + "-另一个"
		l.ok(os.Mkdir(l.home, 0o700))
		l.open()
		l.poll("另一个 FW_HOME 里的停下来说信箱的事", func() bool { return l.state().NeedsYou })
		if now := read(l.tree + "/.fw/mailbox.json"); now != owner {
			l.fail("原来那一件还在 %s，信箱从 %s 成了 %s", old, owner, now)
		}
		if _, all := l.ctl("state"); !strings.Contains(all, old+"/") && !strings.Contains(all, old+`"`) && !strings.Contains(all, old+" ") {
			l.fail("没说信箱是哪儿的那一件的：%s", l.state().Line)
		}
		l.must("stop")
		l.home = old
		l.must("find")
		l.release("干着")
		l.merge(expect{})
	})
}

// r5Owner 是工作树的信箱登记里写的：哪一件、它的任务目录。
func (l *lab) r5Owner() (raw, id, place string) {
	l.Helper()
	raw = read(l.tree + "/.fw/mailbox.json")
	var one string
	l.ok(json.Unmarshal([]byte(raw), &one))
	id, place, _ = strings.Cut(one, " ")
	if id == "" || place == "" {
		l.fail("没摆成：信箱登记该写着编号和目录：%s", raw)
	}
	return
}

// r5Archived 是话里说到的归档，要真的在，里面有上一件的那封信。
func (l *lab) r5Archived(said, letter string) {
	l.Helper()
	for _, dir := range r5Dirs(l.tree + "/.fw") {
		prefix, ok := strings.CutSuffix(dir, "-inbox")
		if ok && strings.HasPrefix(dir, "archive-") && read(l.tree+"/.fw/"+dir+"/1.md") == letter {
			if !strings.Contains(said, l.tree+"/.fw/"+prefix) {
				l.fail("上一件的信归档在 %s，没说：%s", l.tree+"/.fw/"+dir, said)
			}
			return
		}
	}
	l.fail("上一件的信不见了，.fw 里有 %v", r5Dirs(l.tree+"/.fw"))
}

// 接手了别人的信箱，要说出来：原来登记给谁、那一件在哪儿、旧信归档在哪。裁判换过一个，还说得出。这只是告诉你一声，不停下来。
func TestTakingOverMailboxIsSaid(t *testing.T) {
	for what, clientStays := range map[string]bool{"直接接过来": false, "关掉旧客户端再接": true} {
		t.Run(what, func(t *testing.T) {
			r4Doors(t, "none", func(t *testing.T, l *lab) {
				l.book("turn", rule{"when": "start 1", "times": 1, "hold": "第一件干着"}, rule{"when": "start 1", "code": "乙", "hold": "第二件干着"})
				l.open()
				l.untilLog("第一件在干", 1, holding("第一件干着"))
				parent, judge, client := l.r5Old()
				_, id, place := l.r5Owner()
				letter := read(l.tree + "/.fw/inbox/1.md")
				l.poll("任务目录删掉", func() bool { return os.RemoveAll(l.taskDir()) == nil })
				l.poll("旧的父子自己走了", func() bool { return parent.gone() && judge.gone() })
				says := func(where, said string) {
					l.Helper()
					if !strings.Contains(said, id) || !strings.Contains(said, place) {
						l.fail("%s没说信箱原来登记给 %s（%s）：%s", where, id, place, said)
					}
					l.r5Archived(said, letter)
				}
				if !clientStays {
					l.kill(client.Pid, client.Born)
				}
				l.writeSpec(l.dir + "/spec.json")
				code, out := l.ctl("open", l.dir+"/spec.json")
				if code != 0 {
					l.fail("开不了：%d %s", code, out)
				}
				if clientStays {
					l.until("停下来说信箱的事", func(s status) bool { return s.NeedsYou })
					l.kill(client.Pid, client.Born)
					l.must("resume")
				} else {
					says("open 的答复", out)
				}
				l.untilLog("第二件在干", 1, holding("第二件干着"))
				_, all := l.ctl("state")
				says("现状", all)
				if s := l.state(); s.NeedsYou {
					l.fail("接手只要说一声，不该停下来等人：%q", s.Line)
				}
				l.killJudge()
				l.poll("换了裁判也说得出", func() bool { _, all = l.ctl("state"); return strings.Contains(all, id) })
				says("换了裁判以后的现状", all)
				l.release("第二件干着")
				l.untilWait("deliver")
				l.settled()
			})
		})
	}
}

// 原来那一件回来了，信箱已经归了别人：停在暂停上，说清现在归谁、自己的旧信在哪、怎么办。按多少次继续都不抢；照着说的做，走得下去。
func TestOwnerIsToldWhoTookItsMailbox(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "times": 1, "hold": "第一件干着"}, rule{"when": "start 1", "times": 1, "code": "乙", "hold": "第二件干着"}, rule{"when": "start 1", "code": "丙"})
		l.open()
		l.untilLog("第一件在干", 1, holding("第一件干着"))
		_, _, client := l.r5Old()
		letter := read(l.tree + "/.fw/inbox/1.md")
		l.killBoth()
		l.kill(client.Pid, client.Born)
		first := l.home
		l.ok(os.Rename(first, first+"-没挂上"))
		l.home, l.task = first+"-另一个", "T2"
		l.ok(os.Mkdir(l.home, 0o700))
		l.open()
		l.untilLog("第二件在干", 1, holding("第二件干着"))
		_, _, second := l.r5Old()
		raw, id, place := l.r5Owner()
		if place != l.taskDir() {
			l.fail("没摆成：信箱该归第二件 %s，写的是 %s", l.taskDir(), raw)
		}
		other, now := l.home, read(l.tree+"/.fw/inbox/1.md")

		l.ok(os.Rename(first+"-没挂上", first))
		l.home, l.task = first, "T1"
		l.must("find")
		for _, again := range []string{"找回以后", "又按了继续"} {
			l.poll(again+"，说清信箱的事", func() bool {
				_, all := l.ctl("state")
				return l.state().NeedsYou && strings.Contains(all, place)
			})
			s := l.state()
			_, all := l.ctl("state")
			if !s.Gate.Paused {
				l.fail("%s，信箱归了别人，没有停在暂停上：%q", again, s.Line)
			}
			if !strings.Contains(all, id) || !strings.Contains(all, "工作树") || !strings.Contains(all, "停") {
				l.fail("%s，要说清现在归 %s、怎么办（换一棵工作树，或者先停掉那一件）：%s", again, id, all)
			}
			l.r5Archived(all, letter)
			if got := read(l.tree + "/.fw/mailbox.json"); got != raw || read(l.tree+"/.fw/inbox/1.md") != now || second.gone() {
				l.fail("%s，动了第二件的东西：信箱 %s → %s，它的客户端没了=%v", again, raw, got, second.gone())
			}
			l.must("resume")
		}

		l.home, l.task = other, "T2"
		l.must("stop")
		l.home, l.task = first, "T1"
		l.must("resume")
		l.untilWait("deliver")
		l.settled()
	})
}

// U03 在一件事的客户端或检查里管另一件：你点了名的是哪一件，就是哪一件。
func TestCtlFromInsideAnotherTask(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "code": "乙", "hold": "干着"})
		l.open()
		l.untilLog("在干", 1, holding("干着"))
		for _, op := range []string{"state", "pause", "resume", "find", "stop"} {
			c := exec.Command(l.fw, "ctl", op, l.task)
			c.Env = append(l.env(), "FW_TASK=T9", "FW_TASK_ROOT=1-T9的编号", "FW_SEAT=dev", "FW_LAUNCH=1")
			c.Dir = l.dir
			if out, err := c.CombinedOutput(); err != nil {
				l.fail("在 T9 的客户端里对 %s 按 %s：%v：%s", l.task, op, err, out)
			}
		}
		l.poll("都退了", l.noRun)
		l.settled()
	})
}

// U05 客户端还开着就搬了 FW_HOME：它的钩子还往原来的地方报。要么照样走到底，要么说得出是搬了家，照着关掉客户端就好。
func TestMovedHomeWithOpenClientIsNamed(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "code": "甲", "hold": "干着"}, rule{"when": "fix 意见1", "code": "乙"}, rule{"when": "fix 意见2", "code": "丙"})
		l.book("review", rule{"when": "甲|", "open": []string{"意见1"}}, rule{"when": "乙|", "open": []string{"意见2"}})
		l.open()
		l.untilLog("在干", 1, holding("干着"))
		_, _, client := l.r5Old()
		old := l.home
		l.ok(os.Rename(old, old+"-搬了"))
		l.home = old + "-搬了"
		l.must("find")
		l.release("干着")
		var s status
		l.poll("走到底，或者停下来说", func() bool {
			s = l.state()
			return s.wait() == "deliver" || s.NeedsYou
		})
		if s.wait() != "deliver" {
			if _, all := l.ctl("state"); !strings.Contains(all, old+"/") && !strings.Contains(all, old+`"`) && !strings.Contains(all, "搬") {
				l.fail("搬了家，客户端的钩子报不到了，只说 %q", s.Line)
			}
			if !client.gone() {
				l.kill(client.Pid, client.Born)
			}
			l.must("resume")
		}
		l.untilWait("deliver")
		l.settled()
	})
}

// U06 把任务目录整个拷一份放在旁边当备份：停的是备份，不能把原件的客户端收掉，也不能放开它的信箱。
func TestCopiedTaskDirIsNotTheTask(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "code": "乙", "hold": "干着"})
		l.open()
		l.untilLog("在干", 1, holding("干着"))
		_, _, client := l.r5Old()
		owner := read(l.tree + "/.fw/mailbox.json")
		l.killBoth()
		copied := l.home + "/tasks/T1-备份"
		if out, err := exec.Command("cp", "-Rp", l.taskDir(), copied).CombinedOutput(); err != nil {
			l.fail("拷不出来：%v\n%s", err, out)
		}
		l.task = "T1-备份"
		code, out := l.ctl("stop")
		l.task = "T1"
		if client.gone() || read(l.tree+"/.fw/mailbox.json") != owner {
			l.fail("停的是备份，原件的客户端没了=%v，信箱从 %s 成了 %s", client.gone(), owner, read(l.tree+"/.fw/mailbox.json"))
		}
		if code == 0 || !strings.Contains(out, "T1") {
			l.fail("停一份备份，退出 %d，没说清它不是那一件：%s", code, out)
		}
		l.ok(os.RemoveAll(copied))
		l.must("find")
		l.release("干着")
		l.merge(expect{})
	})
}
