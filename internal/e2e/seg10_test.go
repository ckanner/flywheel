package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// 第 10 段：座位每一代先记下开了、再起；一代了结，它名下的东西当场收掉。

// s10Warning 是现状里的提醒（status 里没有这一项）。
func (l *lab) s10Warning() string {
	var s struct{ Warning string }
	json.Unmarshal([]byte(read(l.home+"/tasks/"+l.task+"/state.json")), &s)
	return s.Warning
}

// 机器很忙，座位起来了、活着，就是迟迟没登记，过了 ms.seat：只提醒，不当早退、不再开一个、不停下来；登记上以后提醒就没了。
func TestLiveSeatPastRegistrationDeadline(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.r4Use(r4OverlayFw(t, "slow-seat", "../hook/seat.go", "	task.Must(os.Chdir(task.Config.Tree))\n",
			"	if f, e := os.OpenFile(task.Home+\"/seats-started\", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600); e == nil {\n		f.WriteString(\"x\")\n		f.Close()\n	}\n	time.Sleep(4 * time.Second)\n	task.Must(os.Chdir(task.Config.Tree))\n"))
		l.spec["ms"].(map[string]int)["seat"] = 1500
		l.oneReturn()
		l.open()
		warned := false
		for end := time.Now().Add(20 * time.Second); l.count(ev("did")) == 0; time.Sleep(50 * time.Millisecond) {
			if time.Now().After(end) {
				l.fail("等不到慢慢起来的座位办完第一封信")
			}
			warned = warned || l.s10Warning() != ""
			if s, ok := l.tryState(); ok && (slices.Contains(s.Held, "read") || slices.Contains(s.Held, "startup")) {
				l.fail("座位只是登记得慢，就停下来了：%v %s", s.Held, s.Line)
			}
		}
		if n := len(read(l.home + "/seats-started")); n != 1 || l.s5Events("early.exit") != 0 {
			l.fail("座位只是登记得慢，一共起了 %d 个，记了 %d 次早退", n, l.s5Events("early.exit"))
		}
		if !warned {
			l.fail("过了 ms.seat 还没登记，现状里一句提醒都没有")
		}
		l.poll("登记上了，提醒没了", func() bool { return l.s10Warning() == "" })
		l.merge(expect{})
		l.settled()
	})
}

// 客户端一次次重开，每次一代。用过的那几代收掉，目录不跟着次数涨；停了以后一个不剩。
// 按过的控制，答复取走了就删，out/ 也不涨。
func TestOldGenerationsDoNotPileUp(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		dir := l.home + "/tasks/" + l.task + "/"
		panes := func() int { all, _ := filepath.Glob(dir + "panes/*"); return len(all) }
		replies := func() (n int) {
			all, _ := os.ReadDir(dir + "out")
			for _, e := range all {
				if !e.IsDir() {
					n++
				}
			}
			return n
		}
		l.r4Idle()
		most := panes()
		for i := range 4 { // 活过三秒再杀，不算早退，照样重开
			c := l.client("dev")
			time.Sleep(3500 * time.Millisecond)
			l.kill(c.Pid, c.Born)
			l.poll("客户端重开了", func() bool { n := l.client("dev"); return n.Pid != 0 && n.Pid != c.Pid })
			most = max(most, panes())
			if i == 3 && panes() > 3 {
				l.fail("重开了 %d 次，panes/ 下面留了 %d 个目录", i+1, panes())
			}
		}
		for range 5 {
			l.must("pause")
			l.must("resume")
		}
		if n := replies(); n > 0 {
			l.fail("按了十次控制，答复都取走了，out/ 还留着 %d 份", n)
		}
		l.must("stop")
		l.poll("都退了", l.noRun)
		if n := panes(); n != 0 {
			l.fail("停了以后 panes/ 还留着 %d 个目录（最多时 %d 个）", n, most)
		}
		left, _ := filepath.Glob(dir + "panes/*/*")
		if len(left) > 0 {
			l.fail("停了以后还留着：%s", strings.Join(left, "、"))
		}
		l.settled()
	})
}
