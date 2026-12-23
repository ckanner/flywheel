package main

import (
	"bufio"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// testdata/fuzz.py 的随机客户端拿真的程序再查一遍：查的还是那几件（误放、说不清来由的拦着、攒着办和当场办不一样、最后按的暂停没停住），外加定好的几串，
// 裁判换成管道这一头的。落盘、时钟、检查和评审这些的替身，和 outer_test.go 的对拍用同一套。
// 每样串数：FW_FUZZ，默认四十。

var fuzzFlags = []string{"", "resume", "expired", "rough", "resume,expired,rough", "flip,expired", "resume,ask,rough", "split", "cases"}

func TestSessionFuzzesTheProgram(t *testing.T) {
	runs := 40
	if v := os.Getenv("FW_FUZZ"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			t.Fatalf("FW_FUZZ 要正整数，给的是 %q", v)
		}
		runs = n
	}
	bin := outerBuild(t, nil)
	for _, flags := range fuzzFlags {
		t.Run("设置 "+flags, func(t *testing.T) {
			t.Parallel()
			c := exec.Command(bin, "-test.run=^TestFuzzPart$", "-test.v", "-test.timeout=120m")
			c.Env = append(os.Environ(), fmt.Sprintf("FW_FUZZ_PART=%d %s", runs, flags))
			out, err := c.CombinedOutput()
			said := strings.TrimSpace(string(out))
			if t.Log(said); !strings.Contains(said, "--- PASS: TestFuzzPart") || !strings.Contains(said, "不该有的 0 串") {
				t.Errorf("程序和规矩不一样，或者没走完：%v", err)
			}
		})
	}
}

// fuzzAsk 是 fuzz.py 问的一句。
type fuzzAsk struct {
	Do, Begin, Op, Kind, What, How, SID string
	No                                  *int
	Now, Fail, Away                     bool
	X                                   json.RawMessage
	Seen                                []string
	Born                                int64
	K                                   struct {
		SID, Path, ID, Lack, Src string
		Seat                     []int // 说话的客户端是第几代、哪个启动号
		Born, Length             int64
		Alive, Quota             bool
		Knock                    []int
	}
}

type fuzzJudge struct {
	*outerWorld
	zero    int64 // fuzz.py 自己排的次序从 zero 数起
	away    bool
	letters map[int]gate.Letter
	gens    []task.Generation
	sids    map[string]bool
	pressed int
	asks    int
}

func fuzzNew(t *testing.T, begin string) *fuzzJudge {
	j := outerJudge(t)
	o := &outerWorld{j: j, next: "s1", proofs: map[string]string{}, slow: map[string]bool{}, ready: map[string]*result{}, rids: map[int]string{}, started: map[string]bool{}}
	outer = o
	o.pass(0)
	f := &fuzzJudge{outerWorld: o, letters: map[int]gate.Letter{}, sids: map[string]bool{"s1": true}}
	f.look()
	if f.see(); begin != "new" { // page 摆着交付页；fail 没过一次、又在查，再没过就换启动号
		f.first(1)
		if f.check(begin == "fail"); begin == "fail" {
			f.first(2)
		} else {
			for range 5 {
				if f.j.Gate.Wait == nil {
					f.check(false)
				}
			}
		}
	}
	f.zero = stampNow()
	return f
}

// first 是开头好好的一轮：开始、写完、停下，信办完。
func (f *fuzzJudge) first(n int) {
	l := *f.j.Gate.Letter
	f.hook("start", n, "s1", "s1", nil, "", hook.Note(&l), "", stampNow(), f.size("s1"), true, false, "")
	f.receive()
	f.outerWorld.line("start", n, map[string]string{"prompt": hook.Note(&l)})
	f.code++
	f.receipt()
	f.hook("stop", n, "s1", "s1", nil, "", "", "", stampNow(), f.size("s1"), true, false, "")
	f.receive()
	f.outerWorld.line("end", n, map[string]string{"how": "done"})
	f.look()
	f.see()
}

func (f *fuzzJudge) check(fail bool) {
	fails := []issue{}
	if fail {
		fails = append(fails, issue{"k1", "没过"})
	}
	if f.ready["check"] = &(result{Fails: fails}); !fail {
		f.ready["review"] = &result{Open: []issue{}}
	}
	f.look()
}

func (f *fuzzJudge) size(sid string) int64 {
	if i, err := os.Stat(chatFile(sid)); err == nil {
		return i.Size()
	}
	return 0
}

// chatFile 是一份对话记录在盘上的名字。撤回过一轮的，fuzz.py 给会话号后面加一撇。
func chatFile(path string) string { return task.Dir + "chat-" + path }

func (f *fuzzJudge) hook(op string, no int, sid, path string, seat []int, lack, prompt, src string, born, length int64, alive, quota bool, id string) {
	me := proc.Self()
	m := task.Message{Op: op, Launch: f.j.Gate.Launch, SeatGen: f.j.Seats["dev"].Gen, PID: me.PID, Session: sid, Path: chatFile(path), Prompt: prompt,
		HookPID: 99999999, HookBorn: me.Born + born - f.zero}
	if len(seat) == 2 {
		m.SeatGen, m.Launch = f.gens[seat[0]-1], seat[1]
	}
	if no > 0 {
		m.Turn = fmt.Sprint(no)
	}
	if op == "start" && alive {
		m.HookPID = me.PID
	}
	if quota {
		m.Error = "quota"
	}
	if m = outerLack(m, lack); lack == "session" {
		m.Session = ""
	} else if lack == "path" {
		m.Path = ""
	}
	all := fields(m, map[string]any{})
	all["Born"], all["Boot"], all["ChatSize"] = born, stampBoot(), length
	if op == "session" {
		all["source"] = src
	}
	if id == "" {
		id = "own" + task.Num(no) + op
	}
	saveIn(task.Dir+"in/"+id+".json", all)
}

// press 是你按的一下。裁判不在就先放着。
func (f *fuzzJudge) press(op string, born int64, a ...string) bool {
	f.pressed++
	name := fmt.Sprintf("p%06d.json", f.pressed)
	all := map[string]any{"Op": op, "Args": a, "Born": born, "Boot": stampBoot()}
	saveIn(task.Dir+"in/"+name, all)
	if f.away {
		return true
	}
	f.receive()
	var why string
	return task.Read(task.Dir+"out/"+name, &why) && why == ""
}

func (f *fuzzJudge) when(born int64) int64 {
	if born < 1_000_000 { // split 自己排的次序
		return f.zero + born
	}
	return born
}

func (f *fuzzJudge) do(a fuzzAsk) (did any) {
	j, no := f.j, 0
	if a.No != nil {
		no = *a.No
	}
	wait := "0"
	if j.Gate.Wait != nil {
		wait = task.Num(j.Gate.Wait.ID)
	}
	switch a.Do {
	case "post":
		prompt := "随便聊聊"
		if len(a.K.Knock) == 2 {
			l := f.letters[a.K.Knock[0]]
			l.Knock = a.K.Knock[1]
			prompt = hook.Note(&l)
		}
		if a.Op != "start" {
			prompt = ""
		}
		path := cmp.Or(a.K.Path, a.K.SID)
		f.sids[path] = true
		f.hook(a.Op, no, a.K.SID, path, a.K.Seat, a.K.Lack, prompt, a.K.Src, f.when(a.K.Born), a.K.Length, a.K.Alive, a.K.Quota, a.K.ID)
		if a.Now {
			f.receive()
			f.look()
		}
	case "line":
		rest := map[string]string{"prompt": "随便聊聊"}
		var knock []int
		if a.Kind == "end" {
			var how string
			task.Must(json.Unmarshal(a.X, &how))
			rest = map[string]string{"how": how}
		} else if json.Unmarshal(a.X, &knock); len(knock) == 2 {
			l := f.letters[knock[0]]
			l.Knock = knock[1]
			rest["prompt"] = hook.Note(&l)
		}
		rest["type"], rest["turn"] = a.Kind, fmt.Sprint(no)
		f.sids[a.SID] = true
		w, err := os.OpenFile(chatFile(a.SID), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		task.Must(err)
		_, err = w.WriteString(strings.ReplaceAll(string(task.JSON(rest)), "\n", "") + "\n")
		task.Must(err)
		task.Must(w.Close())
	case "look":
		f.look()
	case "receive":
		f.receive()
	case "tick": // 看一眼，隔一秒再看一眼
		f.look()
		f.pass(1100)
		f.look()
	case "over":
		f.pass(task.GraceWait().Milliseconds() + 1)
		f.look()
	case "code":
		f.code++
	case "receipt":
		f.receipt()
	case "check":
		f.check(a.Fail)
	case "act":
		if a.What == "merge" {
			did = f.press("merge", stampNow(), wait)
		} else {
			did = f.press("rework", stampNow(), wait, "再改改")
		}
		f.look()
	case "pause":
		f.press("pause", stampNow())
	case "resume":
		f.press("resume", f.when(a.Born), a.Seen...)
	case "human":
		away := f.away
		f.away = true
		switch a.What {
		case "press":
			f.press("resume", f.when(a.Born))
		case "freed":
			f.press("quota", f.when(a.Born), "back")
		default:
			f.press("contract", f.when(a.Born), task.Num(j.Gate.Contract+1), "新约定")
		}
		f.away = away
	case "question":
		f.asks++
		q := task.Request{ID: "q" + task.Num(f.asks), Contract: j.Gate.Contract, Question: "题"}
		if path := f.box() + "question.json"; a.Fail {
			task.Put(path, []byte(`{"id":"半份`), 0o600)
		} else {
			task.Save(path, q)
		}
	case "mend":
		task.Must(os.RemoveAll(f.box() + "question.json"))
		f.look()
	case "answer":
		f.press("answer", stampNow(), wait, a.How)
		f.look()
	case "reborn": // 裁判没了又起来，照流水重放
		h := j.h
		if f.j = replay(true); f.j != nil {
			f.j.h = h
			f.j.record("restart", facts{})
		}
		f.look()
	case "unstick":
		f.press("decide", stampNow(), wait, a.How)
		f.look()
	case "freed":
		f.press("quota", stampNow(), "back")
		f.look()
	case "exited": // 客户端没了，裁判自己再开一格，接回原来的会话
		c, next := proc.ClientAt("dev", j.Gate.Launch), f.next
		c.PID, c.Born = 99999999, 1
		task.Save(hook.Path("dev", j.Gate.Launch), c)
		f.session, f.next = j.Thread, j.Thread
		f.look()
		f.next = next
	case "next":
		f.next = a.SID
	case "moved":
		f.session = a.SID
	case "gone":
		f.away = a.Away
	case "now":
		did = stampNow()
	default:
		panic("不认得 " + a.Do)
	}
	return did
}

// see 是裁判现在的样子，fuzz.py 只看这些。
func (f *fuzzJudge) see() map[string]any {
	j := f.j
	g := j.Gate
	j.publish()
	var shown struct{ HookAsked []string }
	task.Must(task.ReadJSON(task.Dir+"state.json", &shown))
	if gen := j.Seats["dev"].Gen; !slices.Contains(f.gens, gen) {
		f.gens = append(f.gens, gen)
	}
	v := map[string]any{"launch": g.Launch, "gen": len(f.gens), "done": g.Done, "checking": j.Stage == "check" || j.Stage == "review", "asked": slices.Contains(j.Held, "hook"),
		"paused": g.Paused, "quota": g.Quota, "seen": append([]string{}, shown.HookAsked...), "session": j.Session, "sid": j.Thread, "mailed": g.Letter != nil}
	acts, lens := len(g.Rework), map[string]int64{}
	if g.Done {
		acts++
	}
	for path := range f.sids {
		lens[path] = f.size(path)
	}
	v["acts"], v["lens"], v["wait"], v["turn"], v["knock"] = acts, lens, nil, nil, nil
	if g.Wait != nil {
		v["wait"] = []any{g.Wait.Kind, g.Wait.ID}
	}
	if n, err := strconv.Atoi(j.Turn); err == nil {
		v["turn"] = []any{j.Thread, n}
	}
	letter := []any{}
	if l := g.Letter; l != nil {
		f.letters[l.ID] = *l
		if letter = []any{l.ID, l.State, l.Tries, l.Lost}; l.State == "knocked" {
			v["knock"] = []int{l.ID, l.Knock}
		}
	}
	v["state"] = map[string]any{"会话": j.Thread, "轮": j.Turn, "忙闲": j.Session, "提醒": j.HookProblem, "停着": j.Held, "信": letter, "额度": g.Quota, "约定": g.Contract}
	return v
}

func fuzzTry(fn func()) (why string) {
	defer func() {
		if e := recover(); e != nil {
			why = fmt.Sprint(e)
		}
	}()
	fn()
	return ""
}

func TestFuzzPart(t *testing.T) {
	runs, flags, ok := strings.Cut(os.Getenv("FW_FUZZ_PART"), " ")
	if !ok {
		t.Skip("由 TestSessionFuzzesTheProgram 来叫")
	}
	c := exec.Command("python3", "-B", "testdata/fuzz.py", "0", runs, flags, "pipe")
	var said strings.Builder
	c.Stderr = &said
	in, err := c.StdinPipe()
	task.Must(err)
	out, err := c.StdoutPipe()
	task.Must(err)
	task.Must(c.Start())
	defer func() { c.Process.Kill(); c.Wait() }()
	var f *fuzzJudge
	for lines := bufio.NewReader(out); ; {
		line, err := lines.ReadBytes('\n')
		if err == io.EOF {
			break
		}
		task.Must(err)
		var a fuzzAsk
		task.Must(json.Unmarshal(line, &a))
		var v map[string]any
		if why := fuzzTry(func() {
			var did any
			if a.Do == "new" {
				f = fuzzNew(t, a.Begin)
			} else {
				did = f.do(a)
			}
			v = f.see()
			v["did"] = did
		}); why != "" { // 裁判不肯读、不肯办，也是毛病
			v = map[string]any{"why": why}
		}
		b, err := json.Marshal(v)
		task.Must(err)
		_, err = in.Write(append(b, '\n'))
		task.Must(err)
	}
	if err := c.Wait(); err != nil {
		t.Errorf("fuzz.py：%v", err)
	}
	t.Log("\n" + said.String())
}
