package e2e

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// 落点：fw 每往盘上写一次、每往外做一件事之前，都报一个名字。先走一遍没人捣乱的，数清有几个；
// 再一个一个来：走到第 n 个就强杀自己，看最后的结果和没断过的是不是一样。

type point struct {
	role, pid, name string
}

func points(home string) (all []point) {
	for _, line := range strings.Split(read(home+"/writes.log"), "\n") {
		if f := strings.SplitN(line, " ", 3); len(f) == 3 {
			all = append(all, point{f[0], f[1], f[2]})
		}
	}
	return all
}

// longest 是这种角色里，走得最长的那个进程经过的落点。
func longest(all []point, role string) (names []string) {
	by := map[string][]string{}
	for _, p := range all {
		if p.role == role {
			by[p.pid] = append(by[p.pid], p.name)
		}
	}
	for _, n := range by {
		if len(n) > len(names) {
			names = n
		}
	}
	return names
}

var refs sync.Map // 门和 host → 没断过的那一遍

type ref struct {
	once sync.Once
	all  []point
}

func reference(t *testing.T, door, host string) []point {
	t.Helper()
	v, _ := refs.LoadOrStore(door+host, new(ref))
	r := v.(*ref)
	r.once.Do(func() {
		l := newLab(t, door, host)
		l.write(l.home+"/writes.log", "")
		l.oneReturn()
		l.open()
		l.merge(expect{})
		r.all = points(l.home)
	})
	if len(r.all) == 0 {
		t.Fatal("没断过的那一遍没走完，数不出落点")
	}
	return r.all
}

// arm 上好一次强杀：这种角色的进程走到第 n 个落点。name 非空，只数叫这个名字的。
func (l *lab) arm(role, name string, n int) {
	l.Helper()
	l.write(l.home+"/writes.log", "")
	l.write(l.home+"/kill.json", fmt.Sprintf(`{"role": %q, "name": %q, "n": %d}`, role, name, n))
}

func (l *lab) killed() bool { _, err := os.Stat(l.home + "/killed"); return err == nil }

func (l *lab) wasKilled() {
	l.Helper()
	if !l.killed() {
		l.Fatal("没有杀到，这次不算")
	}
}

// persist 像一个有耐心的你：动作没成就再按一次，飞轮没了就找回来。直到交付、合并。
func (l *lab) persist() {
	l.Helper()
	spec := l.dir + "/spec.json"
	l.writeSpec(spec)
	l.ctl("open", spec)
	var gone time.Time
	nudge := func() {
		if parent, judge := l.runs(); parent != 0 || judge != 0 {
			gone = time.Time{}
			return
		}
		if gone.IsZero() {
			gone = time.Now()
		}
		if time.Since(gone) < 700*time.Millisecond {
			return
		}
		gone = time.Time{}
		if code, _ := l.ctl("find"); code != 0 {
			l.ctl("open", spec)
		}
	}
	l.until("自己接上，走到交付", func(s status) bool { nudge(); return s.wait() == "deliver" })
	l.until("合并", func(s status) bool {
		nudge()
		if s.wait() == "deliver" {
			l.ctl("merge", strconv.Itoa(s.Gate.Wait.ID))
		}
		return l.state().Gate.Done
	})
	l.user("merge")
	for range 3 {
		if code, _ := l.ctl("stop"); code == 0 {
			break
		}
	}
}

// 每两次写文件之间杀一次。
func TestKillEverywhere(t *testing.T) {
	t.Parallel()
	step := 9
	if os.Getenv("FW_KILL_ALL") != "" {
		step = 1
	}
	for _, door := range []string{"claude", "codex"} {
		all := reference(t, door, host())
		t.Run(door, func(t *testing.T) {
			var mu sync.Mutex
			planned, done := 0, 0
			t.Cleanup(func() {
				t.Logf("%s：计划杀 %d 次（每 %d 个落点杀一个），真的杀到 %d 次", door, planned, step, done)
				if planned != done && !t.Failed() {
					t.Errorf("有 %d 次没杀到", planned-done)
				}
			})
			for _, role := range []string{"judge", "run", "job", "seat", "hook", "ctl"} {
				names := longest(all, role)
				if len(names) == 0 {
					t.Errorf("没有记到 %s 的落点", role)
				}
				for n := 1; n <= len(names); n += step {
					mu.Lock()
					planned++
					mu.Unlock()
					t.Run(fmt.Sprintf("%s-%d-%s", role, n, strings.ReplaceAll(names[n-1], "/", "_")), func(t *testing.T) {
						t.Parallel()
						most := 0
						for range 3 { // 时机差一点，落点个数会差几个；没走到第 n 个就换一块场地再来
							l := newLab(t, door, host())
							l.oneReturn()
							l.arm(role, "", n)
							l.persist()
							if !l.killed() {
								most = max(most, len(longest(points(l.home), role)))
								continue
							}
							if l.host == "rex" {
								l.oneSession()
							}
							l.settled()
							l.verify(expect{hookDies: role == "hook"})
							if got := read(l.tree + "/code.txt"); got != "乙" {
								l.fail("最后的代码是 %q，没断过的是 乙", got)
							}
							mu.Lock()
							done++
							mu.Unlock()
							return
						}
						if most < n { // 没断过的那一遍碰巧多看了几眼，这个落点在这里不存在，不算计划内
							mu.Lock()
							planned--
							mu.Unlock()
							t.Logf("%s 这三遍最多走了 %d 个落点，没有第 %d 个", role, most, n)
							return
						}
						t.Errorf("走到过 %s 的第 %d 个落点，却没杀到", role, n)
					})
				}
			}
		})
	}
}
