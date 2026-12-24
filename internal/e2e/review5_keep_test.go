package e2e

import (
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

// 原则八剩下的几条规矩：留几份、谁用着不收、收不掉怎么办。总的“一轮不比一轮多”在 review5_grow_test.go。

// r5Glob 任务目录里对得上的，给的是相对的名字，排好了。
func (l *lab) r5Glob(pattern string) (all []string) {
	l.Helper()
	paths, err := filepath.Glob(l.taskDir() + "/" + pattern)
	l.ok(err)
	for _, p := range paths {
		all = append(all, strings.TrimPrefix(p, l.taskDir()+"/"))
	}
	slices.Sort(all)
	return all
}

// r5Pages 再返工几回，每回都等到新的交付页。
func (l *lab) r5Pages(n int) {
	l.Helper()
	for range n {
		page := l.untilWait("deliver")
		l.do("rework", strconv.Itoa(page), "再改一点")
		next := l.until("换了一页", func(s status) bool { return s.wait() == "deliver" && s.Gate.Wait.ID != page }).Gate.Wait.ID
		l.ackAll(next)
	}
	l.untilWait("deliver")
}

// r5Swept 等它没了。收是裁判下一眼的事，等得到就行，不钉多快。
func (l *lab) r5Swept(why string, paths ...string) {
	l.Helper()
	there := func(p string) bool { _, err := os.Lstat(l.taskDir() + "/" + p); return err == nil }
	for end := time.Now().Add(10 * time.Second); slices.ContainsFunc(paths, there) && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
	}
	for _, p := range paths {
		if there(p) {
			l.Errorf("%s，还没收：%s", why, p)
		}
	}
}

// r5Token 是很久以前的一个标识：照时间排得比真的早，n 越大越晚。
func r5Token(n int) string { return strconv.Itoa(1000+n) + "-00000000000000" + strconv.Itoa(10+n) }

// keep 不写、写 0，都是 8。
func TestKeepDefaultsToEight(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]func(*lab){"不写": func(l *lab) { delete(l.spec, "keep") }, "写 0": func(l *lab) { l.spec["keep"] = 0 }} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newLab(t, "claude", "none")
			l.oneReturn()
			set(l)
			l.open()
			l.untilWait("deliver")
			var all []string
			for i := range 11 { // 放开过十一份，登记的那件都没了，先后就是摆的先后
				l.ok(os.MkdirAll(l.tree+"/.fw/摆着", 0o700))
				l.write(l.tree+"/.fw/摆着/mailbox.json", strconv.Quote(r5Token(i)+" "+l.dir+"/别处/tasks/没了"))
				path := l.tree + "/.fw/released-" + r5Token(i)
				l.ok(os.Rename(l.tree+"/.fw/摆着", path))
				time.Sleep(20 * time.Millisecond) // 改名的时间分得出先后
				all = append(all, path)
			}
			l.killJudge() // 裁判起来以后收
			l.untilWait("deliver")
			there := func(p string) bool { _, err := os.Stat(p); return err == nil }
			for end := time.Now().Add(10 * time.Second); slices.ContainsFunc(all[:3], there) && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			}
			left := slices.DeleteFunc(slices.Clone(all), func(p string) bool { return !there(p) })
			if !slices.Equal(left, all[3:]) {
				l.Errorf("没配留几份，该留最近的八份，实际留了 %d 份：%v", len(left), left)
			}
			l.merge(expect{})
		})
	}
}

// 敲门没敲成的，输出留最近 keep 份；敲成了的一份不留。只有 codex 那种敲门才有。
func TestFailedQueuesAreKeptByCount(t *testing.T) {
	t.Parallel()
	l := newLab(t, "codex", "none")
	l.oneReturn()
	l.spec["keep"] = 2
	l.spec["ms"].(map[string]int)["hook"] = 1000 // 敲门的命令自己卡住，一秒就算没敲成
	l.open()
	page := l.untilWait("deliver")
	l.write(l.dev+"/queue-hang", "")
	l.do("rework", strconv.Itoa(page), "再改一点")
	var seen []string // 前后有过哪些
	l.poll("三回都没敲成，停下来找你", func() bool {
		for _, q := range l.r5Glob("queue/*") {
			if !slices.Contains(seen, q) {
				seen = append(seen, q)
			}
		}
		s, ok := l.tryState()
		return ok && s.wait() == "stuck"
	})
	slices.Sort(seen)
	if len(seen) < 3 {
		l.fail("没摆成：没敲成的该前后有过三份，见过 %v", seen)
	}
	last := seen[len(seen)-2:]
	l.r5Swept("配的是留两份，更早没敲成的", seen[:len(seen)-2]...)
	if now := l.r5Glob("queue/*"); !slices.Equal(now, last) {
		l.Errorf("没敲成的该留最近两份 %v，实际 %v", last, now)
	}
	l.ok(os.Remove(l.dev + "/queue-hang"))
	l.do("decide", strconv.Itoa(l.state().Gate.Wait.ID), "keep")
	next := l.until("换了一页", func(s status) bool { return s.wait() == "deliver" && s.Gate.Wait.ID != page }).Gate.Wait.ID
	l.ackAll(next)
	var now []string
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if now = l.r5Glob("queue/*"); slices.Equal(now, last) {
			break
		}
	}
	if !slices.Equal(now, last) {
		l.Errorf("后来敲成了：敲成的一份不留，没敲成的那两份 %v 照旧留着，实际 %v", last, now)
	}
	l.merge(expect{stuck: []string{"nodoor"}})
}

// 守护没话说的一份不留；有话的，开发、规划各留最近 keep 份，不混在一起数。还活着的那个的不动。
func TestGuardOutputIsKeptPerRole(t *testing.T) {
	r4Doors(t, "rex", func(t *testing.T, l *lab) {
		l.oneReturn()
		l.spec["keep"] = 2
		l.spec["plan"] = map[string]any{"door": l.door, "command": []string{built.fake, "client", "--lab", l.dir + "/plan", "--door", l.door}}
		l.open()
		l.untilWait("deliver")
		live := l.r5Glob("dev-guard-*.out")
		l.closePane("dev") // 你关掉开发那一格再重开：那一个守护退了
		l.until("停下来等你", func(s status) bool { return slices.Contains(s.Held, "dev") })
		l.do("reopen", "dev")
		l.until("接着来", func(s status) bool { return len(s.Held) == 0 && s.wait() == "deliver" })
		l.poll("那一格又开着", func() bool { return l.pane("dev") != nil && l.clientPid() != 0 })
		l.r5Pages(1) // 新的守护活着，又过了一页：要收也收过了
		if now := slices.DeleteFunc(l.r5Glob("dev-guard-*.out"), func(p string) bool { return slices.Contains(live, p) }); len(now) != 1 {
			l.Errorf("开发的新守护还活着，它的输出该在，眼下一句话没有也不许收，实际 %v", now)
		}
		l.r5Swept("上一个守护退了，它一句话也没说", live...)
		plant := func(role string, n int) (all []string) { // 以前的守护留下的，有话
			for i := range n {
				path := role + "-guard-" + r5Token(i) + ".out"
				l.write(l.taskDir()+"/"+path, "守护说了一句")
				age := time.Now().Add(time.Duration(i-100) * time.Minute)
				l.ok(os.Chtimes(l.taskDir()+"/"+path, age, age))
				all = append(all, path)
			}
			return
		}
		dev, plan := plant("dev", 5), plant("plan", 4)
		l.must("stop")
		l.poll("都退了", l.noRun)
		for role, all := range map[string][]string{"dev": dev, "plan": plan} {
			if left := l.r5Glob(role + "-guard-*.out"); !slices.Equal(left, all[len(all)-2:]) {
				l.Errorf("%s：守护都退了，有话的该留最近两份、没话的一份不留，实际 %v", role, left)
			}
		}
		l.settled()
	})
}

// 申诉还没定：对着哪一次评审提的、证据核对得怎么样、评审怎么回的，你裁定之前都用得着，不算在 keep 里。
// 定了以后照新旧收：核对那一份的编号和检查的不是一个数，数字大不等于新。
func TestDisputedOutputIsNotCollected(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "code": "甲"}, rule{"when": "fix 意见1", "times": 1, "do": "dispute", "issue": "意见1"},
			rule{"when": "rework", "times": 1, "code": "改1"}, rule{"when": "rework", "times": 1, "code": "改2"}, rule{"when": "rework", "times": 1, "code": "改3"})
		l.book("review", rule{"when": "甲|", "times": 1, "open": []string{"意见1"}})
		l.book("appeal", rule{"when": "", "kept": true})
		l.r4Use(blindFw(t))
		l.spec["keep"] = 1
		l.open()
		q := l.untilWait("dispute")
		l.r5Looked("judge", 100)
		var used []string
		for _, kind := range []string{"review", "verify", "appeal"} {
			all := l.r5Glob("rounds/*/" + kind + "-*/out/result.json")
			if len(all) != 1 {
				l.Errorf("等你裁定的时候，%s 的结果该还在，实际 %v", kind, all)
			}
			for _, p := range all {
				used = append(used, filepath.Dir(filepath.Dir(p)))
			}
		}
		l.do("decide", strconv.Itoa(q), "dev")
		l.r5Pages(3)
		// 核对的编号照流水数，后来的检查可能正好编到同一个号，合住一个文件夹：那一夹还新，不算
		used = slices.DeleteFunc(used, func(p string) bool {
			return !strings.Contains(p, "/review-") && len(l.r5Glob(filepath.Dir(p)+"/check-*")) > 0
		})
		l.r5Swept("申诉早定了，又来过三页，配的是留一份", used...)
		l.merge(expect{dropped: []string{"意见1"}})
	})
}

// 一份收不掉，别的照收，活照干，也不为它停下来等你。
func TestStuckLeftoverDoesNotBlockWork(t *testing.T) {
	t.Parallel()
	l := newLab(t, "claude", "none")
	turns := []rule{{"when": "start 1", "code": "甲"}}
	for i := range 5 {
		turns = append(turns, rule{"when": "rework", "times": 1, "code": "改" + strconv.Itoa(i)})
	}
	l.book("turn", turns...)
	l.spec["keep"] = 1
	l.open()
	l.untilWait("deliver")
	first := l.r5Glob("rounds/*")
	stuck := l.r5Glob("rounds/*/check-*/out/result.json")
	if len(first) != 1 || len(stuck) != 1 {
		l.fail("没摆成：头一页该只有一份，实际 %v %v", first, stuck)
	}
	l.r5Pin(l.taskDir() + "/" + stuck[0])
	l.r5Pages(1)
	second := slices.DeleteFunc(l.r5Glob("rounds/*"), func(p string) bool { return p == first[0] })
	if len(second) != 1 {
		l.fail("没摆成：第二页该多出一份，实际 %v", second)
	}
	l.r5Pages(3)
	l.r5Swept("头一份收不掉，后面这一份收得掉", second...)
	if read(l.taskDir()+"/"+stuck[0]) == "" {
		l.fail("没摆成：摆的那一份该是删不掉的")
	}
	if s := l.state(); len(s.Held) != 0 || s.wait() != "deliver" {
		l.Errorf("只是收不掉一份旧输出，却停下来了：%v %s", s.Held, s.wait())
	}
	l.merge(expect{})
}

// r5Pin 让这个文件删不掉，收场以前放开。
func (l *lab) r5Pin(path string) {
	l.Helper()
	l.Cleanup(func() { unix.Chflags(path, 0) })
	l.ok(unix.Chflags(path, unix.UF_IMMUTABLE))
}

// r5Waiter 是挂着等信的那一个钩子，和它的条子。
func (l *lab) r5Waiter() (pid int, bornAt int64, slip string) {
	l.Helper()
	l.poll("挂着等的只有一个，条子也只有一张", func() bool {
		pid = 0
		n := 0
		for _, e := range l.log() {
			if e.Ev == "waiter" && born(e.Pid) == e.Born {
				pid, bornAt = e.Pid, e.Born
				n++
			}
		}
		slips := l.r5Glob("wait/*")
		if n != 1 || len(slips) != 1 {
			return false
		}
		slip = slips[0]
		return true
	})
	return
}

// 等信的钩子被杀了，它的条子没人收：下一个裁判起来收掉。还活着的那个的不动。
func TestKilledWaiterLeavesNoSlip(t *testing.T) {
	t.Parallel()
	l := newLab(t, "claude", "none")
	l.oneReturn()
	l.r4Use(blindFw(t))
	l.open()
	l.untilWait("deliver")
	pid, at, slip := l.r5Waiter()
	l.killJudge()
	l.r5Looked("judge", 100)
	if _, err := os.Stat(l.taskDir() + "/" + slip); err != nil {
		l.fail("等信的那个还活着，它的条子却没了：%v", err)
	}
	l.kill(pid, at)
	l.killJudge()
	l.r5Swept("等信的那个被杀了，裁判也重新起来了", slip)
	l.settled()
}

// 停止的时候有一样收不掉：照样算停成，别的照收，说得出剩的是哪一样。
func TestStuckLeftoverDoesNotBlockStop(t *testing.T) {
	t.Parallel()
	l := newLab(t, "claude", "none")
	l.oneReturn()
	l.open()
	l.untilWait("deliver")
	pid, at, slip := l.r5Waiter()
	l.r5Pin(l.taskDir() + "/" + slip)
	l.kill(pid, at)
	l.armAfter("ctl", "rename", 1) // 再留一样收得掉的：问在不在的条子递出去了，自己没来得及收就被杀
	for range 20 {
		if l.ctl("find"); l.killed() {
			break
		}
	}
	l.wasKilled()
	code, out := l.ctl("stop")
	l.poll("都退了", l.noRun)
	if code != 0 || !l.stopDone() {
		l.Errorf("一样收不掉，停止也跟着不成：退出 %d，停妥=%v：%s", code, l.stopDone(), out)
	}
	if _, err := os.Lstat(l.taskDir() + "/" + slip); err != nil {
		l.fail("没摆成：这张条子该是删不掉的：%v", err)
	}
	if left := append(l.r5Glob("in/probe/*"), l.r5Glob("out/probe/*")...); len(left) != 0 {
		l.Errorf("一样收不掉，别的也没收：%v", left)
	}
	if !strings.Contains(out, slip) {
		l.Errorf("没说剩了 %s：%s", slip, out)
	}
	if says := l.r5Says(); !strings.Contains(says, slip) {
		l.Errorf("现状里没说剩了 %s：%s", slip, says)
	}
}

// 给检查铺副本，铺到一半你按了暂停：放下，铺了一半的那一份当场收掉。留到停止才收，暂停、继续几回就多出几份整个仓库。
func TestPausedCopyLeavesNothing(t *testing.T) {
	t.Parallel()
	l := newLab(t, "claude", "none")
	l.oneReturn()
	git, err := exec.LookPath("git")
	l.ok(err)
	l.ok(os.MkdirAll(l.dir+"/bin", 0o700))
	l.write(l.dir+"/卡住", "")
	// 文件都铺下去了，命令还没退；测试拿走“卡住”才往下走
	l.ok(os.WriteFile(l.dir+"/bin/git", []byte(fmt.Sprintf(`#!/bin/sh
case " $* " in *' checkout-index '*)
  '%[1]s' "$@" || exit
  : > '%[2]s/铺下去了'
  while test -e '%[2]s/卡住'; do sleep 0.05; done; exit;;
esac
exec '%[1]s' "$@"
`, git, l.dir)), 0o700))
	l.open()
	l.poll("铺到一半", func() bool { _, err := os.Stat(l.dir + "/铺下去了"); return err == nil })
	if len(l.r5Glob("rounds/*/*/tree")) != 1 {
		l.fail("没摆成：正在铺的副本该有一份，实际 %v", l.r5Glob("rounds/*/*/tree"))
	}
	l.do("pause")
	if s := l.state(); !s.Gate.Paused {
		l.fail("按了暂停，没停下来：%+v", s)
	}
	var left []string
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if left = l.r5Glob("rounds/*/*/tree"); len(left) == 0 {
			break
		}
	}
	if len(left) != 0 {
		l.Errorf("暂停着，铺了一半的副本还没收：%v", left)
	}
	l.ok(os.Remove(l.dir + "/卡住"))
	l.do("resume")
	l.merge(expect{})
}

// 要收的那个目录自己读不了：里面有什么、收没收掉都不知道，不能当成空的不吭声。停止照样算停成，说得出是哪个目录。
func TestUnreadableLeftoversAreSaid(t *testing.T) {
	t.Parallel()
	l := newLab(t, "claude", "none")
	l.oneReturn()
	l.open()
	l.untilWait("deliver")
	dir := l.taskDir() + "/queue"
	l.ok(os.MkdirAll(dir+"/"+r5Token(1), 0o700))
	l.write(dir+"/"+r5Token(1)+"/command.out", "没敲成")
	l.Cleanup(func() { os.Chmod(dir, 0o700) })
	l.ok(os.Chmod(dir, 0))
	code, out := l.ctl("stop")
	l.poll("都退了", l.noRun)
	if code != 0 || !l.stopDone() {
		l.Errorf("读不了一个要收的目录，停止也跟着不成：退出 %d，停妥=%v：%s", code, l.stopDone(), out)
	}
	if says := l.r5Says(); !strings.Contains(out, "queue") || !strings.Contains(says, "queue") {
		l.Errorf("没说 queue/ 读不了、不知道收没收掉：停止说 %q，现状说 %s", out, says)
	}
	l.ok(os.Chmod(dir, 0o700))
}
