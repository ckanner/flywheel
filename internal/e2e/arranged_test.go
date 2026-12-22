package e2e

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// 有的落点只在时机碰巧的那一遍才走到。计划照一遍基准排，基准碰巧走了这样一条路，十二遍再来都够不着，
// 计划和杀到的就对不上。对付的办法不是放宽，是把那条路用事件摆出来、单独一个用例在那里杀：
// 摆出来的用例杀过的那一处代码，整套里够不着才许放过，汇总里列出是哪几处，多于 maxSpared 个就算失败。

// maxSpared 是整套杀一遍（每扇门）最多放过几个落点。
const maxSpared = 2

// arranged 是摆出来的那几条路：名字、怎么摆、摆好以后要在哪几个落点上杀。
var arranged = []struct {
	name    string
	setup   func(l *lab)
	targets func(all []point) []target
}{
	{"TestKillWhileRecordingHealthy", healthyFirst, healthyTargets},
}

// target 是计划杀的一个落点：哪个进程实例的第几个（从 1 数）。
type target struct {
	inst string
	n    int
}

var arrangedRefs sync.Map // 门、host、哪条路 → 摆好以后没断过的那一遍

func arrangedReference(t *testing.T, door, host, name string, setup func(l *lab)) *ref {
	t.Helper()
	v, _ := arrangedRefs.LoadOrStore(fmt.Sprint(door, host, name), new(ref))
	r := v.(*ref)
	r.once.Do(func() {
		l := newLab(t, door, host)
		l.write(l.home+"/writes.log", "")
		setup(l)
		l.persist(false)
		var err error
		if r.all, err = points(l.home); err != nil {
			l.fail("摆好以后没断过的那一遍，落点记录不可信：%v", err)
		}
		l.settled()
		l.verify(expect{})
		r.happened = l.happened()
	})
	if len(r.all) == 0 {
		t.Fatal("摆好以后没断过的那一遍没走完，数不出落点")
	}
	return r
}

// arrangedFor 是哪个摆出来的用例在这一处代码杀过：同一种进程、同一处代码，在它要杀的落点里。没有就是空。
func arrangedFor(t *testing.T, door, inst, place string) string {
	t.Helper()
	kind := strings.SplitN(inst, "#", 2)[0]
	for _, a := range arranged {
		ref := arrangedReference(t, door, host(), a.name, a.setup)
		insts := byInstance(ref.all)
		for _, p := range a.targets(ref.all) {
			q := insts[p.inst][p.n-1]
			if strings.SplitN(p.inst, "#", 2)[0] == kind && codeOf(p.inst, q.place) == codeOf(inst, place) {
				return a.name + " 杀过这一处"
			}
		}
	}
	return ""
}

// healthyFirst 摆出来：客户端活过了启动期、裁判还没记它就绪，裁判下一眼看客户端时才记“就绪”。
// 头一封信先不干，等事件里有了“就绪”才干；其余和 oneReturn 一样。
func healthyFirst(l *lab) {
	l.book("turn", rule{"when": "start 1", "code": "甲", "hold": "就绪以后"}, rule{"when": "fix 意见1", "code": "乙"})
	l.book("review", rule{"when": "甲|", "open": []string{"意见1"}})
	events, gate := l.home+"/tasks/"+l.task+"/events.jsonl", l.dev+"/go/就绪以后"
	stop := make(chan struct{})
	l.Cleanup(func() { close(stop) })
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
			}
			if strings.Contains(read(events), `"kind":"healthy"`) {
				os.MkdirAll(filepath.Dir(gate), 0o700)
				os.WriteFile(gate, nil, 0o600)
				return
			}
		}
	}()
}

// healthyTargets 是裁判记“就绪”以后、记下一件事以前的那些落点，每一处代码只留头一次。
func healthyTargets(all []point) (out []target) {
	insts := byInstance(all)
	seen := map[string]bool{}
	for _, inst := range slices.Sorted(maps.Keys(insts)) {
		if !strings.HasPrefix(inst, "judge#") {
			continue
		}
		for n, p := range insts[inst] {
			key := codeOf(inst, p.place)
			if strings.HasSuffix(p.place, "<healthy") && !p.probing() && !seen[key] {
				seen[key] = true
				out = append(out, target{inst, n + 1})
			}
		}
	}
	return out
}

// 交回前连跑五遍的第五遍：基准那一遍碰巧在这条路上，十二遍都没够着。这里摆出来，在记“就绪”的每一处代码上各杀一次。
func TestKillWhileRecordingHealthy(t *testing.T) {
	t.Parallel()
	a := arranged[0]
	for _, door := range []string{"claude", "codex"} {
		ref := arrangedReference(t, door, host(), a.name, a.setup)
		targets := a.targets(ref.all)
		if len(targets) == 0 {
			t.Fatalf("%s：摆好了，裁判记“就绪”那几步一步也没走到：摆法失效了", door)
		}
		insts := byInstance(ref.all)
		t.Run(door, func(t *testing.T) {
			for _, p := range targets {
				steps := insts[p.inst]
				t.Run(fmt.Sprintf("%s-%d-%s", p.inst, p.n, strings.ReplaceAll(steps[p.n-1].name, "/", "_")), func(t *testing.T) {
					t.Parallel()
					if killOne(t, door, steps, p.inst, p.n, a.setup, false, "乙", ref.happened) == "" {
						t.Errorf("摆好了，还是十二遍都没走到 %s 的第 %d 个落点（%s）", p.inst, p.n, steps[p.n-1].place)
					}
				})
			}
		})
	}
}

// 放过的规矩只认摆出来的用例真的杀过的那几处代码：那几处要认得出，同一个裁判的别处一处都不能沾光。
func TestArrangedSparesOnlyWhatItKills(t *testing.T) {
	t.Parallel()
	a := arranged[0]
	ref := arrangedReference(t, "claude", host(), a.name, a.setup)
	insts, kills := byInstance(ref.all), map[string]bool{}
	for _, p := range a.targets(ref.all) {
		kills[codeOf(p.inst, insts[p.inst][p.n-1].place)] = true
	}
	yes, no := 0, 0
	for inst, steps := range insts {
		for _, q := range steps {
			want := strings.HasPrefix(inst, "judge#") && kills[codeOf(inst, q.place)]
			if got := arrangedFor(t, "claude", inst, q.place) != ""; got != want {
				t.Errorf("%s 的 %s：放过=%v，该是 %v", inst, q.place, got, want)
			}
			if want {
				yes++
			} else {
				no++
			}
		}
	}
	if yes == 0 || no == 0 {
		t.Fatalf("没摆成：杀过的 %d 处，没杀过的 %d 处", yes, no)
	}
	t.Logf("%d 个落点在杀过的 %d 处代码上，其余 %d 个都不放过", yes, len(kills), no)
}
