package e2e

import (
	"fmt"
	"maps"
	"os"
	"slices"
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

func reference(t *testing.T, door, host string, long bool) []point {
	t.Helper()
	v, _ := refs.LoadOrStore(fmt.Sprint(door, host, long), new(ref))
	r := v.(*ref)
	r.once.Do(func() {
		l := newLab(t, door, host)
		l.write(l.home+"/writes.log", "")
		l.way(long)
		l.persist(long)
		l.settled()
		l.verify(expect{})
		r.all = points(l.home)
	})
	if len(r.all) == 0 {
		t.Fatal("没断过的那一遍没走完，数不出落点")
	}
	return r.all
}

func (l *lab) way(long bool) {
	if long {
		l.longWay()
	} else {
		l.oneReturn()
	}
}

// arm 上好一次强杀：这种角色的进程走到第 n 个落点。name 非空，只数叫这个名字的。
// who 是 parent，杀的是起它的那个。
func (l *lab) arm(role, name string, n int, who ...string) {
	l.Helper()
	l.write(l.home+"/writes.log", "")
	l.write(l.home+"/kill.json", fmt.Sprintf(`{"role": %q, "name": %q, "n": %d, "who": %q}`, role, name, n, strings.Join(who, "")))
}

func (l *lab) killed() bool { _, err := os.Stat(l.home + "/killed"); return err == nil }

func (l *lab) wasKilled() {
	l.Helper()
	if !l.killed() {
		l.Fatal("没有杀到，这次不算")
	}
}

// persist 像一个有耐心的你：动作没成就再按一次，飞轮没了就找回来。直到交付、合并。
// long 是长的那条路：答题、裁定、改约定、返工、点头都要你来。
func (l *lab) persist(long bool) {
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
	told := map[string]bool{}
	once := func(key string, args ...string) { // 按几次都行，账上只记一件
		l.ctl(args...)
		if !told[key] {
			told[key] = true
			l.user(args...)
		}
	}
	for end := time.Now().Add(90 * time.Second); ; time.Sleep(25 * time.Millisecond) {
		if time.Now().After(end) {
			l.fail("没能自己接上、走到合并")
		}
		nudge()
		s, ok := l.tryState() // 开一件事那一步被杀了，可能还没有现状：接着推，不算失败
		if !ok {
			continue
		}
		if s.Gate.Done {
			break
		}
		id := ""
		if s.Gate.Wait != nil {
			id = strconv.Itoa(s.Gate.Wait.ID)
		}
		switch s.wait() {
		case "question":
			once("answer "+id, "answer", id, "1")
		case "dispute":
			once("decide "+id, "decide", id, "review")
		case "stuck":
			l.fail("卡住了：%s", s.Gate.Wait.Arg)
		case "deliver":
			changed := slices.ContainsFunc(slices.Collect(maps.Keys(s.Texts)), func(k string) bool { return strings.HasPrefix(k, "contract ") })
			switch {
			case long && !changed:
				once("contract", "contract", strconv.Itoa(s.Gate.Contract+1), "多一条")
			case long && len(s.Gate.Rework) == 0:
				once("rework", "rework", id, "再大一点")
			default:
				for rid, k := range s.Gate.Rework {
					if k == nil || *k != *s.Gate.Wait.Key {
						l.ctl("ack", id, rid)
					}
				}
				l.ctl("merge", id)
			}
		}
	}
	l.user("merge")
	for range 3 {
		if code, _ := l.ctl("stop"); code == 0 {
			break
		}
	}
}

// longWay 把会往盘上写东西的事都走一遍。
func (l *lab) longWay() {
	l.book("turn", rule{"when": "contract", "code": "丙"}, rule{"when": "rework", "code": "丁"}, rule{"when": "start 1", "times": 1, "do": "question"},
		rule{"when": "start 1", "code": "甲"}, rule{"when": "fix 意见1", "times": 1, "do": "dispute", "issue": "意见1"}, rule{"when": "意见1", "code": "乙"})
	l.book("check", rule{"when": "丙|", "times": 1, "child": true})
	l.book("review", rule{"when": "甲|", "open": []string{"意见1"}})
	l.book("appeal", rule{"kept": true})
}

// 每两次写文件之间杀一次。
func TestKillEverywhere(t *testing.T) { killAll(t, false, 9, "乙") }

// 长的那条路也杀一遍：答题、申诉、裁定、改约定、返工、点头，每一步的写盘都在里面。
func TestKillLongWay(t *testing.T) { killAll(t, true, 31, "丁") }

func killAll(t *testing.T, long bool, step int, final string) {
	t.Parallel()
	if os.Getenv("FW_KILL_ALL") != "" {
		step = 1
	}
	for _, door := range []string{"claude", "codex"} {
		all := reference(t, door, host(), long)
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
							l.way(long)
							l.arm(role, "", n)
							l.persist(long)
							l.poll("飞轮退了", func() bool { p, j := l.runs(); return p == 0 && j == 0 }) // 回完话以后还有几步收尾，也在数里
							if !l.killed() {
								most = max(most, len(longest(points(l.home), role)))
								continue
							}
							if l.host == "rex" {
								l.oneSession()
							}
							l.settled()
							l.verify(expect{hookDies: role == "hook"})
							if got := read(l.tree + "/code.txt"); got != final {
								l.fail("最后的代码是 %q，没断过的是 %q", got, final)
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
