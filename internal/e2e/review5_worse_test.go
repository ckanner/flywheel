package e2e

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// 第五轮评审 BJ01、BJ02、BJ04、BJ05、BJ07、BJ08：本来就对的行为，没有测试看着，改“系统读不了”的时候改坏过。都不带 Rex，真走一遍。

// worseLab 是一块不带 Rex 的场地。
func worseLab(t *testing.T) *lab {
	t.Helper()
	t.Parallel()
	return newLab(t, "claude", "none")
}

// checking 开到第一条检查正在跑、不放手，返回它的登记。
func (l *lab) checking() (j s5Job) {
	l.Helper()
	l.book("check", rule{"when": "", "times": 1, "hold": "查着"})
	l.open()
	l.untilLog("在查", 1, holding("查着"))
	l.poll("检查登记成正在跑", func() bool {
		if all := l.s5Jobs("check"); len(all) == 1 {
			j = all[0]
		}
		return j.Phase == "running"
	})
	return j
}

// shut 把一处改成这样的权限，返回改回去的办法；半路没过也会改回去。
func (l *lab) shut(path string, mode os.FileMode) (back func()) {
	l.Helper()
	st, err := os.Stat(path)
	l.ok(err)
	back = func() { os.Chmod(path, st.Mode().Perm()) }
	l.Cleanup(back)
	l.ok(os.Chmod(path, mode))
	return back
}

// BJ01 开发、规划两格都没了，开发那一格的守护登记这时读不了：还不知道旧的那一组收没收完，这一眼就到此为止，不许接着去开规划那一格。
func TestUnclearSeatOpensNoOther(t *testing.T) {
	l := worseLab(t)
	l.spec["plan"] = map[string]any{"door": l.door, "command": []string{built.fake, "client", "--lab", l.dir + "/plan", "--door", l.door}}
	l.book("turn", rule{"when": "start 1", "times": 1, "hold": "站着"}, rule{"when": "start 1", "code": "甲"})
	l.open()
	l.untilLog("开发在干", 1, holding("站着"))
	l.untilLog("两格都起来了", 2, ev("open"))
	l.r5Steady()
	var all []proc
	guards := map[string]string{"dev": l.taskDir() + "/dev-guard.json", "plan": l.taskDir() + "/plan-guard.json"}
	l.poll("两格的守护都登记了", func() bool { return read(guards["dev"]) != "" && read(guards["plan"]) != "" })
	for _, p := range l.procs() { // 守护先死，客户端再死：登记留着，下一任要照它去收
		if strings.HasPrefix(p.Args, l.fw+" guard ") {
			all = append(all, p)
		}
	}
	if len(all) != 2 {
		l.unset("守护该有两个，找到 %d 个", len(all))
	}
	back := l.shut(guards["dev"], 0)
	for _, p := range all {
		l.kill(p.Pid, born(p.Pid))
	}
	for _, e := range l.log() {
		if e.Ev == "open" && born(e.Pid) == e.Born {
			unix.Kill(e.Pid, unix.SIGKILL)
		}
	}
	s := l.until("停下来等人", func(s status) bool { return s.NeedsYou })
	if n := l.count(ev("open")); n != 2 {
		l.fail("开发那一格收没收完还读不了，就又开了 %d 个客户端：%q", n-2, s.Line)
	}
	back()
	l.settled()
}

// BJ02 检查登记删不掉（jobs/ 不让写），这时按暂停：当场答没收完，说得出是哪里；裁判不倒，不算一次故障。写不进、删不掉和读不了是两回事。
func TestJobRecordThatCannotBeRemoved(t *testing.T) {
	l := worseLab(t)
	l.checking()
	_, judge := l.runs()
	jobs := l.taskDir() + "/jobs"
	back := l.shut(jobs, 0o500)
	if code, said := l.ctl("pause"); !strings.Contains(said, jobs) {
		l.fail("登记删不掉，暂停的答复（退出 %d）没说没收完：%q", code, said)
	}
	l.until("停下来等人", func(s status) bool { return s.NeedsYou })
	if f := l.s3Failure(); f.At != 0 {
		l.fail("只是登记删不掉，却算了一次故障：%s", read(l.taskDir()+"/failure.json"))
	}
	if _, now := l.runs(); now != judge {
		l.fail("只是登记删不掉，裁判倒了一回：原来 %d，现在 %d", judge, now)
	}
	back()
	l.settled()
}

// BJ05 同一个场面：停着的原因是“没收完”（jobs）。改好以后按 find 就解得开，只剩你自己按的暂停；不用再按 resume。
func TestFindIsEnoughForWhatWasNotCollected(t *testing.T) {
	l := worseLab(t)
	l.checking()
	back := l.shut(l.taskDir()+"/jobs", 0o500)
	l.ctl("pause") // 答什么看上一条
	s := l.until("停下来等人，写着两样", func(s status) bool { return s.NeedsYou && len(s.Held) == 2 })
	back()
	l.must("find")
	if now := l.state(); !slices.Equal(now.Held, []string{"user"}) {
		l.fail("改好以后按了 find，该只剩 user，实际 %v（原来 %v）", now.Held, s.Held)
	}
	l.must("resume")
	l.untilWait("deliver")
	l.settled()
}

// BJ04 盘掉了一下：整棵工作树不见了，裁判看过一眼信箱，又回来了。一眼说明不了什么：检查接着跑，不停下来叫人。
// 搬走的时候裁判停在两眼之间：一眼看到一半时不见，赶上的是清扫座位只看一眼那个老毛病，见 review5_unread_test.go。
func TestTreeGoneForOneLook(t *testing.T) {
	l := worseLab(t)
	// Pause at completed operations. Sampling the last file read with
	// SIGSTOP can miss the interval or catch a read before it runs.
	const listed = `paths, err = task.List("in")`
	const inspected = `m := InspectMail(op, state)`
	l.r4Use(overlayFw(t, "missing-tree-once", []edit{
		{"../../cmd/fw/judge.go", listed, listed + `
			if err == nil { _ = task.Reading("/bj04/listed") }`},
		{"../proc/mailbox.go", inspected, inspected + `
			if os.IsNotExist(err) && m.Box == "没有信箱" { _ = task.Reading("/bj04/missing") }
			if err == nil && m.Box == "本号" && m.Place == "本处" { _ = task.Reading("/bj04/present") }`},
	}))
	j := l.checking()
	judge := l.r5Steady()
	was := born(judge)
	pause := func(file string) blind { return blind{Role: "judge", File: "^/bj04/" + file + "$", Times: -1} }
	seen := func(file string) int { return len(l.glances("judge", "^/bj04/"+file+"$")) }
	l.blind(pause("listed"))
	l.poll("裁判列完收件夹", func() bool { return seen("listed") == 1 })
	l.ok(os.Rename(l.tree, l.tree+"-掉了"))
	l.Cleanup(func() { os.Rename(l.tree+"-掉了", l.tree) })
	l.blind(pause("missing"))
	l.poll("裁判查过锁和信箱，确实都不在", func() bool { return seen("missing") == 1 })
	l.ok(os.Rename(l.tree+"-掉了", l.tree))
	l.blind(watch("judge", `^/bj04/(present|missing)$`))
	l.poll("回来以后又看了几眼，或者已经停下", func() bool {
		return seen("present") >= 3 || len(l.state().Held) > 0
	})
	l.blind()
	if was == 0 || born(judge) != was || seen("missing") != 1 || seen("present") < 3 {
		l.fail("未由同一裁判核对信箱一次缺失和三次恢复：%+v", l.glances("judge", "^/bj04/"))
	}
	if s := l.state(); len(s.Held) != 0 || s.NeedsYou {
		l.fail("工作树只不见了一眼，就停下来叫人：held=%v %q", s.Held, s.Line)
	}
	if born(j.Leader.Pid) != j.Leader.Born || l.count(func(e entry) bool { return e.Ev == "job" && e.Kind == "check" }) != 1 {
		l.fail("工作树只不见了一眼，正在跑的检查就被收掉了")
	}
	l.release("查着")
	l.merge(expect{})
}

// BJ07 裁判、检查的组长、worker 都被杀了，检查的命令成了孤儿，它的登记又读不了：停下来等人。改好权限按继续，
// 先把旧命令收掉，再起新的一条；不许两条一起跑，也不许留下它。
func TestResumeCollectsTheOldCheckFirst(t *testing.T) {
	l := worseLab(t)
	j := l.checking()
	var old entry
	for _, e := range l.log() {
		if e.Ev == "job" && e.Kind == "check" {
			old = e
		}
	}
	if old.Pid == 0 || born(old.Pid) != old.Born {
		l.unset("找不到正在跑的检查命令：%+v", old)
	}
	_, judge := l.runs()
	files, err := os.ReadDir(l.taskDir() + "/jobs")
	l.ok(err)
	if len(files) != 1 {
		l.unset("检查登记该有一份，有 %d 份", len(files))
	}
	back := l.shut(l.taskDir()+"/jobs/"+files[0].Name(), 0)
	// 三个先都停住再杀：不然先没的那个一没，剩下的就去收尾了
	was := map[int]int64{judge: born(judge), j.Worker.Pid: j.Worker.Born, j.Leader.Pid: j.Leader.Born}
	for _, sig := range []unix.Signal{unix.SIGSTOP, unix.SIGKILL} {
		for _, pid := range []int{judge, j.Worker.Pid, j.Leader.Pid} {
			if pid <= 0 || was[pid] == 0 || born(pid) != was[pid] && sig == unix.SIGSTOP {
				l.unset("要停住的进程 %d 对不上", pid)
			}
			unix.Kill(pid, sig)
		}
	}
	l.poll("三个都没了", func() bool {
		for pid, b := range was {
			if born(pid) == b {
				return false
			}
		}
		return true
	})
	if born(old.Pid) != old.Born {
		l.unset("检查的命令没有留下来")
	}
	l.until("停下来等人", func(s status) bool { return s.NeedsYou })
	if born(old.Pid) != old.Born {
		l.unset("登记读不了的时候，检查的命令就没了")
	}
	back()
	l.must("resume")
	l.untilLog("又起了一条检查", 2, func(e entry) bool { return e.Ev == "job" && e.Kind == "check" })
	if born(old.Pid) == old.Born {
		l.fail("按了继续，旧的检查命令 %d 没人收，又起了一条新的", old.Pid)
	}
	l.untilWait("deliver")
	l.settled()
}

// BJ08 信箱的登记写着这个目录、编号却是以前同名那一件的（那一件没放开就删了）。整个数据目录拷走一份，对着拷来的按停止：
// 它是复制品，说清原件在哪，什么都不收。原件的父子都不在、客户端还开着，正好能被收错。
func TestCopyIsSeenThroughAnOldMailbox(t *testing.T) {
	l := worseLab(t)
	j := l.checking()
	client := l.clientPid()
	was := born(client)
	first, home := l.taskDir(), l.home+"-备份"
	l.killBoth()
	l.poll("检查跟着收了", func() bool { return born(j.Leader.Pid) != j.Leader.Born })
	box := read(l.mail() + "mailbox.json")
	if !strings.Contains(box, first) {
		l.unset("信箱登记里没有任务目录：%s", box)
	}
	l.write(l.mail()+"mailbox.json", `"1797966512729609000-82830179f255fe7c `+first+`"`)
	l.ok(os.MkdirAll(home+"/tasks", 0o700))
	if out, err := exec.Command("cp", "-Rp", first, home+"/tasks/"+l.task).CombinedOutput(); err != nil {
		l.fail("拷不出来：%v %s", err, out)
	}
	if was == 0 || born(client) != was {
		l.unset("客户端没留下来")
	}
	code, said := l.at([]string{"FW_HOME=" + home}, "ctl", "stop", l.task)
	time.Sleep(200 * time.Millisecond)
	if born(client) != was {
		l.fail("对着复制品按停止，收掉了原件的客户端 %d（退出 %d）：%s", client, code, said)
	}
	if code == 0 || !strings.Contains(said, "复制品") || !strings.Contains(said, first) {
		l.fail("对着复制品按停止，该说它是 %s 的复制品，实际退出 %d：%s", first, code, said)
	}
	l.write(l.mail()+"mailbox.json", box)
	l.settled()
}
