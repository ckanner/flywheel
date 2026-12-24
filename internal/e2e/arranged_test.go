package e2e

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// 有的落点只在时机碰巧的那一遍才走到。计划照一遍基准排，基准碰巧走了这样一条路，十二遍再来都够不着，
// 计划和杀到的就对不上。对付的办法不是放宽，是把那条路用事件摆出来、单独一个用例在那里杀：
// 整套里够不着的落点，只有落在下面这张名单上的代码位置才许放过，别处一处都不许，哪怕摆出来的用例也在那里杀过。

// unreached 是名单：哪一个动作、经过哪几句、裁判最近记下的是哪种事，和管着它的是哪几条用例。最多两处。
// 同一行代码，头一轮和后面的轮次现场不一样，所以两条都要：放过之前当场把这几条都杀一回，真杀到、都走完，才算有人管。
var unreached = []struct {
	name, fn, text, last string
	by                   []string
}{
	{"write", "func judge(", `status.Enter("收件")`, "hook.stop", []string{"TestKillWhileStopHookReadsEnd", "TestKillWhileLaterStopHookReadsEnd"}},
	{"rename", "func judge(", `status.Enter("收件")`, "hook.stop", []string{"TestKillWhileStopHookReadsEnd", "TestKillWhileLaterStopHookReadsEnd"}},
}

const maxUnreached = 2 // 名单最多几处。要加，先问定规矩的人

// onList 是这个落点在名单上的哪一处；不在是 -1。
func onList(inst, place string) int {
	for i, u := range unreached {
		at := lineOf("cmd/fw/judge.go", u.fn, u.text)
		if strings.HasPrefix(inst, "judge#") && strings.HasPrefix(place, u.name+"<") && strings.HasSuffix(place, "<"+u.last) &&
			slices.ContainsFunc(at, func(f string) bool { return strings.Contains(place, f) }) {
			return i
		}
	}
	return -1
}

// arranged 是摆出来的那几条路：名字、怎么摆、摆好以后要在哪几个落点上杀。
var arranged = []arrangement{
	{"TestKillWhileRecordingHealthy", healthyFirst, healthyTargets, nil},
	{"TestKillWhileStopHookReadsEnd", endInHook, endInHookTargets, func(later bool) bool { return !later }},
	{"TestKillWhileTurnStartsDuringScan", startInScan, startInScanTargets, nil},
	{"TestKillWhileLaterStopHookReadsEnd", endInLaterHook, endInLaterHookTargets, func(later bool) bool { return later }},
}

type arrangement struct {
	name    string
	setup   func(l *lab)
	targets func(all []point) []target
	when    func(later bool) bool // 要杀在头一轮还是评审退回以后；空的都行
}

// target 是计划杀的一个落点：哪个进程实例的第几个（从 1 数）。
type target struct {
	inst string
	n    int
}

var arrangedRefs sync.Map // 门、host、哪条路 → 摆好以后没断过的那一遍

// 摆的时候要赶在裁判两眼之间，偶尔赶不上，走的就是平常那条路：换一块场地再摆，最多六遍，每一遍都照样核对到底。
func arrangedReference(t *testing.T, door, host, name string, setup func(l *lab), targets func(all []point) []target) *ref {
	t.Helper()
	v, _ := arrangedRefs.LoadOrStore(fmt.Sprint(door, host, name), new(ref))
	r := v.(*ref)
	r.once.Do(func() {
		for try := 1; try <= 6; try++ {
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
			if len(targets(r.all)) > 0 {
				return
			}
			t.Logf("%s：第 %d 遍没摆成，没走到要杀的那几步", door, try)
		}
	})
	if len(r.all) == 0 {
		t.Fatal("摆好以后没断过的那一遍没走完，数不出落点")
	}
	return r
}

var spares sync.Map // 门、host、名单上哪一处 → 管着它的那几条当场杀过没有

type spare struct {
	once sync.Once
	ok   bool
}

// sparedBy 是凭什么放过这个落点：在名单上，管着它的那几条用例又当场都在这一处真杀到、走完了。不能放过就是空。
func sparedBy(t *testing.T, door, inst, place string) string {
	t.Helper()
	i := onList(inst, place)
	if i < 0 {
		return ""
	}
	v, _ := spares.LoadOrStore(fmt.Sprint(door, host(), i), new(spare))
	s := v.(*spare)
	s.once.Do(func() { // 哪一条杀不到、走不完，这里就失败了，ok 还是假
		for _, name := range unreached[i].by {
			if !killedAt(t, door, name, func(inst, place string) bool { return onList(inst, place) == i }) {
				return
			}
		}
		s.ok = true
	})
	if !s.ok {
		return ""
	}
	return strings.Join(unreached[i].by, "、") + " 刚在这一处杀过"
}

// killedAt 让一条摆出来的用例在挑中的那几个落点上各杀一次。一个也没挑中、有一个没杀到，都不算。
func killedAt(t *testing.T, door, name string, pick func(inst, place string) bool) bool {
	t.Helper()
	a := arranged[slices.IndexFunc(arranged, func(a arrangement) bool { return a.name == name })]
	ref := arrangedReference(t, door, host(), a.name, a.setup, a.targets)
	insts, n := byInstance(ref.all), 0
	for _, p := range a.targets(ref.all) {
		if !pick(p.inst, insts[p.inst][p.n-1].place) {
			continue
		}
		if n++; !killArrangedOnce(t, door, a, ref, p) {
			return false
		}
	}
	return n > 0
}

// killArrangedOnce 杀摆出来的一个落点。摆的是头一轮还是后面的轮次，就要杀在那里：偶尔别的轮次碰巧也走了这条路，换一块场地再来。
func killArrangedOnce(t *testing.T, door string, a arrangement, ref *ref, p target) bool {
	t.Helper()
	var in *lab
	setup := func(l *lab) { in = l; a.setup(l) }
	for range 3 {
		if killOne(t, door, byInstance(ref.all)[p.inst], p.inst, p.n, setup, false, "乙", ref.happened) == "" {
			return false
		}
		if a.when == nil || a.when(killedAfterReview(in)) {
			return true
		}
		t.Logf("杀到了，可不是要的那一轮，再来")
	}
	return false
}

// killedAfterReview：裁判被杀的时候，头一轮评审的结果记下了没有。比的是那一笔的时刻和强杀记录写下的时刻。
func killedAfterReview(l *lab) bool {
	i, err := os.Stat(l.home + "/killed")
	l.ok(err)
	for _, line := range strings.Split(read(l.home+"/tasks/"+l.task+"/events.jsonl"), "\n") {
		var e struct {
			Kind string
			At   int64
		}
		if json.Unmarshal([]byte(line), &e) == nil && e.Kind == "review.result" {
			return e.At < i.ModTime().UnixMilli()
		}
	}
	return false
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
func TestKillWhileRecordingHealthy(t *testing.T) { killArranged(t, 0) }

// 量 Rex 1.0.1 基准的那一遍（codex，judge#1 第 129 步）：记录里的“结束”和停下的钩子一起到了，裁判先收信，
// “结束”就是在收停下的钩子时读到、记下的，不是平常那一眼。和 Rex 无关，只看谁先到。
func TestKillWhileStopHookReadsEnd(t *testing.T) { killArranged(t, 1) }

// 量预览版基准的那一遍（codex，judge#1 第 695 步）：裁判一眼里读两遍记录，扫代码以前一遍、以后一遍。
// 正扫着，新的一轮开始了，开始的钩子还没到：“开始”是第二遍读到、记下的。同样只看谁先到。
func TestKillWhileTurnStartsDuringScan(t *testing.T) { killArranged(t, 2) }

// 长路强杀 claude 那一遍没够着的四个落点都在后面的轮次里：评审退回以后那一轮，停下的钩子也落在两眼之间。
func TestKillWhileLaterStopHookReadsEnd(t *testing.T) { killArranged(t, 3) }

func killArranged(t *testing.T, which int) {
	t.Parallel()
	a := arranged[which]
	if a.name != t.Name() {
		t.Fatalf("名字对不上：表里是 %s", a.name) // 放过的时候点的是这个名字
	}
	for _, door := range []string{"claude", "codex"} {
		ref := arrangedReference(t, door, host(), a.name, a.setup, a.targets)
		targets := a.targets(ref.all)
		if len(targets) == 0 {
			t.Fatalf("%s：摆好了，要杀的那几步一步也没走到：摆法失效了", door)
		}
		insts := byInstance(ref.all)
		t.Run(door, func(t *testing.T) {
			for _, p := range targets {
				steps := insts[p.inst]
				t.Run(fmt.Sprintf("%s-%d-%s", p.inst, p.n, strings.ReplaceAll(steps[p.n-1].name, "/", "_")), func(t *testing.T) {
					t.Parallel()
					if !killArrangedOnce(t, door, a, ref, p) {
						t.Errorf("摆好了，还是没在要的那一轮杀到 %s 的第 %d 个落点（%s）", p.inst, p.n, steps[p.n-1].place)
					}
				})
			}
		})
	}
}

// endInHook 摆在头一轮，endInLaterHook 摆在评审退回以后那一轮。
func endInHook(l *lab)      { stopBetweenLooks(l, 1) }
func endInLaterHook(l *lab) { stopBetweenLooks(l, 2) }

// stopBetweenLooks 摆出来：这一轮干完活，回执和“结束”先不写；把裁判停住，再放它写完、去投停下的信；
// 信到了收件夹，再让裁判接着走：它醒来先收信，收信时才读到“结束”。
func stopBetweenLooks(l *lab, turn int) {
	rules := []rule{{"when": "start 1", "code": "甲"}, {"when": "fix 意见1", "code": "乙"}}
	rules[turn-1]["linger"] = "裁判停住以后"
	l.book("turn", rules...)
	l.book("review", rule{"when": "甲|", "open": []string{"意见1"}})
	// 裁判多半睡着，停住的就是两眼之间。醒来还没到下一眼，才走得到名单上那两处：隔得长一些，停住的那一会儿用不完
	l.spec["ms"] = map[string]int{"poll": 2000, "grace": 500, "lost": 700, "hook": 5000}
	dir, gate := l.home+"/tasks/"+l.task, l.dev+"/go/裁判停住以后"
	stop := make(chan struct{})
	l.Cleanup(func() { close(stop) })
	until := func(f func() bool) bool {
		for !f() {
			select {
			case <-stop:
				return false
			case <-time.After(5 * time.Millisecond):
			}
		}
		return true
	}
	go func() { // 不在测试的协程里：不许调会让测试失败的那些
		release := func() { os.MkdirAll(filepath.Dir(gate), 0o700); os.WriteFile(gate, nil, 0o600) }
		if !until(func() bool {
			return strings.Contains(read(l.dev+"/log.jsonl"), "裁判停住以后") && strings.Count(read(dir+"/events.jsonl"), `"kind":"hook.start"`) >= turn
		}) {
			return
		}
		defer release()
		// 刚记下“开始”的那一眼还没看完：这时停住它，它醒来先读记录，不是先收信。等流水静下来再停。
		size, since := 0, time.Now()
		if !until(func() bool {
			if n := len(read(dir + "/events.jsonl")); n != size {
				size, since = n, time.Now()
			}
			return time.Since(since) >= 250*time.Millisecond
		}) {
			return
		}
		var judge struct {
			Pid  int   `json:"pid"`
			Born int64 `json:"born"`
		}
		json.Unmarshal([]byte(read(dir+"/judge.json")), &judge)
		if judge.Pid <= 0 || judge.Born == 0 || born(judge.Pid) != judge.Born {
			return
		}
		unix.Kill(judge.Pid, unix.SIGSTOP)
		defer func() {
			if born(judge.Pid) == judge.Born {
				unix.Kill(judge.Pid, unix.SIGCONT)
			}
		}()
		release()
		end := time.Now().Add(10 * time.Second)
		until(func() bool {
			mail, _ := filepath.Glob(dir + "/in/*.json")
			return time.Now().After(end) || slices.ContainsFunc(mail, func(p string) bool { return strings.Contains(read(p), `"Op":"stop"`) })
		})
	}()
}

// 停下的钩子在两眼之间到了，收完还没到下一眼：裁判换到“收件”，写自己的登记。平常那条路是收完就看，走不到这里
// （`b738d758` 上逐点强杀 claude 那一遍，十二遍没够着的就是这两步）。
func endInHookTargets(all []point) []target      { return stopTargets(all, false) }
func endInLaterHookTargets(all []point) []target { return stopTargets(all, true) }

func stopTargets(all []point, later bool) []target {
	seen := false
	all = slices.Clone(all)
	for i, p := range all { // 只要那一轮的：评审的结果记下以前，还是以后。号还得照原来的数，不能把别的拿掉
		if seen = seen || strings.HasSuffix(p.place, "<review.result"); seen != later {
			all[i].place = "不算"
		}
	}
	out := through(all, lineOf("cmd/fw/judge.go", "func (j *runner) receiveHook(", "j.transcript(t)"),
		lineOf("cmd/fw/turn.go", "func (j *runner) lines(", "j.record(kind, facts{ID: e.Turn, Gen: gen, Cursor: pos})"))
	var after []point
	for _, p := range all {
		if !strings.HasSuffix(p.place, "<hook.stop") {
			p.place += "<不算" // 只要“停下”刚记完的那一次；号还得照原来的数，不能把别的拿掉
		}
		after = append(after, p)
	}
	rare := through(after, lineOf("cmd/fw/judge.go", "func judge(", `status.Enter("收件")`), []string{"<hook.stop"})
	if len(rare) < len(unreached) { // 名单上的没走全，就是没摆成，再摆一遍
		return nil
	}
	return append(out, rare...)
}

// startInScan 摆出来：返工那一封敲到了，“开始”先不写。git 换成替身：裁判扫代码、要列文件的时候放行，
// 等“开始”写进记录才真的去列；开始的钩子等裁判记下“开始”才去投信。
func startInScan(l *lab) {
	l.book("turn", rule{"when": "start 1", "code": "甲"}, rule{"when": "fix 意见1", "code": "乙"})
	l.book("review", rule{"when": "甲|", "open": []string{"意见1"}})
	l.book("turn-hooks", rule{"when": "-", "times": 1}, rule{"when": "-", "times": 1, "before": "扫代码时", "began": "记下开始以后"})
	real, err := exec.LookPath("git")
	l.ok(err)
	l.ok(os.MkdirAll(l.dir+"/bin", 0o700))
	l.ok(os.MkdirAll(l.dev+"/go", 0o700))
	l.ok(os.WriteFile(l.dir+"/bin/git", []byte(fmt.Sprintf(`#!/bin/sh
case " $* " in *" ls-files "*)
	if grep -q '"name":"扫代码时"' '%[1]s/log.jsonl' 2>/dev/null && mkdir '%[1]s/scanned' 2>/dev/null; then
		: > '%[1]s/go/扫代码时'
		i=0; until grep -q '"name":"记下开始以后"' '%[1]s/log.jsonl' || [ $i -ge 500 ]; do i=$((i+1)); sleep 0.02; done
	fi;;
esac
exec '%[2]s' "$@"
`, l.dev, real)), 0o700))
	stop := make(chan struct{})
	l.Cleanup(func() { close(stop) })
	events, gate := l.home+"/tasks/"+l.task+"/events.jsonl", l.dev+"/go/记下开始以后"
	go func() {
		for strings.Count(read(events), `"kind":"transcript.start"`)+strings.Count(read(events), `"kind":"hook.start"`) < 2 {
			select {
			case <-stop:
				return
			case <-time.After(5 * time.Millisecond):
			}
		}
		os.WriteFile(gate, nil, 0o600)
	}()
}

func startInScanTargets(all []point) []target {
	return through(all, lineOf("cmd/fw/judge.go", "func (j *runner) poll(", `if !j.look("对话记录", readChat) || s.Turn != "" {`),
		lineOf("cmd/fw/turn.go", "func (j *runner) lines(", `j.record("transcript.start", d)`))
}

// lineOf 从现在的源码里找这一句在第几行，位置里就是这样写的；找不到返回空。
func lineOf(file, fn, text string) (out []string) {
	in := false
	for i, line := range strings.Split(read("../../"+file), "\n") {
		in = in && line != "}" || strings.HasPrefix(line, fn)
		if in && strings.TrimSpace(line) == text {
			out = append(out, fmt.Sprintf("<%s:%d<", filepath.Base(file), i+1))
		}
	}
	return out
}

// through 是裁判经过这几句的落点，每一处代码只留头一次。
func through(all []point, frames ...[]string) (out []target) {
	missed := func(place string) bool { // 哪一句都要经过；同样的一句在函数里写了几处，经过哪一处都算
		return slices.ContainsFunc(frames, func(lines []string) bool {
			return !slices.ContainsFunc(lines, func(f string) bool { return strings.Contains(place, f) })
		})
	}
	insts, seen := byInstance(all), map[string]bool{}
	for _, inst := range slices.Sorted(maps.Keys(insts)) {
		for n, p := range insts[inst] {
			key := codeOf(inst, p.place)
			if !strings.HasPrefix(inst, "judge#") || p.probing() || seen[key] || missed(p.place) {
				continue
			}
			seen[key] = true
			out = append(out, target{inst, n + 1})
		}
	}
	return out
}

// 放过的规矩只认名单：最多两处，每一处管着它的用例都真摆得到那里；别的落点，哪怕摆出来的用例也杀过，一处都不能沾光。
func TestOnlyTheListIsSpared(t *testing.T) {
	t.Parallel()
	if len(unreached) > maxUnreached {
		t.Fatalf("名单上有 %d 处，最多 %d 处", len(unreached), maxUnreached)
	}
	yes, no, killed, listed := 0, 0, 0, ""
	for _, a := range arranged {
		ref := arrangedReference(t, "claude", host(), a.name, a.setup, a.targets)
		insts, on := byInstance(ref.all), map[int]bool{}
		for _, p := range a.targets(ref.all) {
			if i := onList(p.inst, insts[p.inst][p.n-1].place); i >= 0 {
				on[i], listed = true, insts[p.inst][p.n-1].place
			} else {
				killed++ // 摆出来的用例在这里杀过，可它不在名单上
			}
		}
		for i, u := range unreached {
			if slices.Contains(u.by, a.name) && !on[i] {
				t.Errorf("名单上第 %d 处（%s）说有 %s 管着，它一次也没走到那里", i+1, u.name, a.name)
			}
		}
		for inst, steps := range insts {
			for _, q := range steps {
				if onList(inst, q.place) >= 0 {
					yes++
				} else {
					no++
				}
			}
		}
	}
	if yes == 0 || killed == 0 || no < 100*yes {
		t.Fatalf("没摆成：名单上的 %d 个，不在名单上的 %d 个，其中摆出来杀过的 %d 个", yes, no, killed)
	}
	if by := sparedBy(t, "claude", "judge#1", listed); !strings.Contains(by, "TestKillWhileStopHookReadsEnd") || !strings.Contains(by, "TestKillWhileLaterStopHookReadsEnd") {
		t.Errorf("%s 在名单上，两条用例也走得到，却没放过：%q", listed, by)
	}
	for _, p := range []string{"write<judge.go:1<hook.stop", "write<x.go:1<hook.start", "git<judge.go:116<hook.stop"} {
		if sparedBy(t, "claude", "judge#1", p) != "" {
			t.Errorf("%s 不在名单上，也放过了", p)
		}
	}
	t.Logf("%d 个落点在名单上，其余 %d 个都不放过，其中 %d 个摆出来的用例也杀过", yes, no, killed)
}
