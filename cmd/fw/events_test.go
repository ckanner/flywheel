package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

func newJudge(t *testing.T) *runner {
	t.Helper()
	t.Setenv("FW_HOME", t.TempDir())
	was := task.Config // 设置是全局的：上一条留下的客户端、期限，会让后面的裁判真去开座位
	t.Cleanup(func() { task.Config = was })
	task.Init("judge", "T1")
	task.Config.Tree = t.TempDir()
	task.Config.MS.Quiet = 1 // 最后一道关要的安静另有查法（TestSessionFuzzesTheProgram、TestOuterLayerFollowsSpec），别的测试不陪它等
	attach()
	return &runner{State: task.New()}
}

// soon 当作离上次读收件已经过了一秒：读不明的那一份隔一秒才再看，测试不真等。只拨收件的，信箱、清理那几样各有各的钟。
func (j *runner) soon() {
	j.nextRetry = 0
	for p, r := range j.issues {
		if strings.HasPrefix(p, task.Dir+"in/") {
			r.since = r.since.Add(-time.Second)
			j.issues[p] = r
		}
	}
}

// attach 和正式的一样接手：开任务时就有一份空流水，往后的读写都走当初打开的那个目录。
func attach() {
	task.Must(os.MkdirAll(task.Dir, 0o700)) // 手里还是上一个任务的目录，这几步不能走 task 里的读写
	f, err := os.OpenFile(task.Dir+"events.jsonl", os.O_CREATE, 0o600)
	task.Must(err)
	task.Must(f.Close())
	task.Attach()
}

// s10Seat 让测试自己当这一代开发座位里的客户端：先记下开了这一代，再登记。投进收件夹的钩子消息要带 s10Gen。
const s10Gen = task.Generation("dev1")

func s10Seat(j *runner, r proc.Record) proc.Record {
	r.SeatGen = s10Gen
	if s := j.Seats["dev"]; s == nil || !s.Gen.Matches(s10Gen) {
		j.record("launch", facts{ID: "dev", Gen: s10Gen})
	}
	task.Save(hook.Path("dev", 1), proc.Client{Record: r, Launch: 1})
	return r
}

func TestReplayInputsOnly(t *testing.T) {
	j := newJudge(t)
	j.record("restart", facts{})
	d := facts{Code: "first"}
	j.record("step", d)
	n := j.Gate.Letter.ID
	j.record("opening", facts{})
	j.record("step", facts{Code: "next", Receipt: n})
	j.record("check.result", facts{Result: &result{Fails: []issue{{"x", "检查失败"}}}})
	j.record("step", facts{Code: "next"})
	j.record("step", facts{Code: "next"})
	j.record("ctl.pause", facts{ID: "a", Message: &task.Message{Op: "pause"}})
	want := task.JSON(j.State)
	if len(j.Mail) != 2 || j.Texts["check x"] != "检查失败" || !j.Gate.Paused {
		t.Fatal(string(want))
	}
	log := task.Events(false)
	for raw := range bytes.Lines(log) {
		var fields map[string]any
		if json.Unmarshal(raw, &fields) != nil || len(fields) != 4 || fields["kind"] == nil || fields["at"] == nil || fields["data"] == nil || bytes.Contains(raw, []byte(`"gate":`)) {
			t.Fatal(string(raw))
		}
	}
	task.Remove(task.Dir + "state.json")
	task.Put(task.Dir+"events.jsonl", append(log, []byte(`{"seq":`)...), 0600)
	path := mailDir() + "inbox/" + task.Num(n) + ".md"
	task.Remove(path)
	got := replay(true)
	if !bytes.Equal(want, task.JSON(got.State)) || !bytes.Equal(task.Events(false), log) {
		t.Fatal("重放与实时状态不一致")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("回放写了信箱")
	}
	got.record("ctl.resume", facts{ID: "b", Message: &task.Message{Op: "resume"}})
	if replay(false).Gate.Paused {
		t.Fatal("修复半行后没接着走")
	}
}
func TestTransientReadError(t *testing.T) {
	j := newJudge(t)
	task.Must(exec.Command("git", "init", "-q", task.Config.Tree).Run())
	path := task.Config.Tree + "/.fw/cases.json"
	task.Put(path, []byte("{"), 0600)
	if j.snapshot().Code != "" || j.Gate.Paused {
		t.Fatal("读到半行就停了")
	}
	task.Put(path, []byte("{}"), 0600)
	if j.snapshot().Code == "" || j.failed != 0 {
		t.Fatal("文件恢复后没有自行继续")
	}
	task.Put(path, []byte("{"), 0600)
	for n := 1; n <= readLimit; n++ {
		if j.snapshot().Code != "" || j.Gate.Paused != (n == readLimit) {
			t.Fatalf("一直读不全，第 %d 次：停了 %v", n, j.Gate.Paused)
		}
	}
	if !strings.Contains(j.Problem, path) {
		t.Fatalf("停是停了，没说是哪个文件：%q", j.Problem)
	}
}

func TestJudgeIgnoresMailboxAndConsumesHook(t *testing.T) {
	j := newJudge(t)
	t.Setenv("FW_HOST", "none")
	t.Setenv("REX_SERVER", "")
	task.Must(exec.Command("git", "init", "-q", task.Config.Tree).Run())
	host.FromEnv().Register()
	judge(-1, &proc.Judge{})
	task.Put(mailDir()+"done/1.json", []byte("{}"), 0600)
	c := exec.Command("git", "-C", task.Config.Tree, "-c", "core.hooksPath=/dev/null", "status", "--porcelain", "--untracked-files=all")
	out, err := c.Output()
	task.Must(err)
	if len(out) != 0 {
		t.Fatal(string(out))
	}
	s10Seat(j, proc.Self())
	m := task.Message{Op: "session", Launch: 1, SeatGen: s10Gen, PID: os.Getpid(), Session: "abc", Path: task.Dir + "chat"}
	saveIn(task.Dir+"in/hook.json", m)
	j.input(task.Files("in"))
	if j.Thread != "abc" || len(task.Files("in")) != 0 || len(task.Files("out")) != 0 {
		t.Fatal("钩子没处理完或留下了答复")
	}
}

func TestPanel(t *testing.T) {
	j := newJudge(t)
	for _, why := range []string{"nodoor", "noreceipt", "noprogress", "user", "dev", "plan", "run", "seat", "jobs"} {
		if strings.HasPrefix(why, "no") {
			j.Gate.Wait = &gate.Wait{Kind: "stuck", Arg: why}
		} else {
			j.Held = []string{why}
		}
		j.panel()
		if !j.Needs || j.Line == "" || strings.Contains(j.Line, why) || len([]rune(j.Line)) > 20 {
			t.Errorf("%s 得到 %q", why, j.Line)
		}
	}
}

func TestLateKnockWhileWriting(t *testing.T) {
	j := newJudge(t)
	task.Must(exec.Command("git", "init", "-q", task.Config.Tree).Run())
	path := task.Config.Tree + "/code"
	task.Put(path, []byte("before"), 0600)
	start := j.snapshot()
	d := facts{Code: start.Code, Table: start.Table}
	j.record("restart", facts{})
	j.record("step", d)
	letter := j.Gate.Letter.ID
	old := hook.Note(j.Gate.Letter)
	d.Lost = true
	j.record("step", d)
	if old == hook.Note(j.Gate.Letter) {
		t.Fatal("没有重敲")
	}
	d.Lost = false
	s10Seat(j, proc.Self())
	hooked := func(op, prompt string) {
		me := proc.Self()
		saveIn(task.Dir+"in/"+task.Token()+".json", task.Message{Op: op, Launch: 1, SeatGen: s10Gen, PID: me.PID, HookPID: me.PID, HookBorn: me.Born, Session: "s", Path: task.Dir + "chat", Turn: "late", Prompt: prompt})
		j.input(task.Files("in"))
	}
	hooked("start", old)
	task.Put(path, []byte("half"), 0600)
	task.Put(task.Config.Tree+"/.fw/cases.json", []byte("{"), 0600)
	j = replay(true)
	j.h = &host.Host{Mode: "none"}
	s10Seat(j, proc.Self())
	j.tick()
	if j.failed != 0 || j.view != start || j.Gate.Letter.State != "received" || j.Gate.Letter.Used[0] != j.Gate.Letter.Knocks[0] {
		t.Fatalf("忙时读了半截代码或作废信件 %+v", j.Gate.Letter)
	}
	task.Put(path, []byte("after"), 0600)
	task.Put(task.Config.Tree+"/.fw/cases.json", []byte("{}"), 0600)
	task.Save(mailDir()+"done/"+task.Num(letter)+".json", map[string]any{"letter": letter, "how": "changed"})
	hooked("stop", "")
	after := j.snapshot()
	if after.Code == start.Code || j.record("step", j.observe(after)) != "check" || j.Gate.Letter.ID != letter || j.Gate.Letter.State != "done" {
		t.Fatal("停下后没有一起收代码、表和回执")
	}
}

func TestTranscriptBeforeHook(t *testing.T) {
	for _, first := range []string{"start", "stop", "end"} {
		t.Run(first, func(t *testing.T) {
			j := newJudge(t)
			task.Must(exec.Command("git", "init", "-q", task.Config.Tree).Run())
			j.record("restart", facts{})
			snap := j.snapshot()
			j.record("step", facts{Code: snap.Code, Table: snap.Table})
			me := proc.Self()
			me = s10Seat(j, me)
			m := task.Message{Op: "session", PID: me.PID, Launch: 1, SeatGen: s10Gen, HookPID: me.PID, HookBorn: me.Born, Session: "s", Path: task.Dir + "chat"}
			post := func(op string) {
				m.Op = op
				saveIn(task.Dir+"in/hook.json", m)
				j.input(task.Files("in"))
			}
			post("session")
			m.Turn, m.Prompt = "turn", hook.Note(j.Gate.Letter)
			line := task.JSON(map[string]string{"type": "start", "turn": m.Turn, "prompt": m.Prompt})
			task.Put(m.Path, append(line, '\n'), 0600)
			task.Put(task.Config.Tree+"/code", []byte("changed"), 0600)
			j.h = &host.Host{Mode: "none"}
			j.tick()
			j = replay(true)
			if j.Session != "busy" || j.Turns[turnKey(m.SeatGen, m.Turn, m.Session)] || j.view != snap || j.Gate.Letter.State != "knocked" {
				t.Fatal("记录抢先验信或没有挡住下一次敲门")
			}
			switch first {
			case "start":
				post("start")
				// 记录里先看见它开了，代码是在那以后变的，可能就是它干的：这一轮只看开头那一份，信照收；停下再看，信才作废
				if j.Gate.Letter.State != "received" || j.view != snap {
					t.Fatalf("一轮开着，不该拿它中途写下的去判：信 %+v，看的是 %+v", j.Gate.Letter, j.view)
				}
				post("stop")
				j.h = &host.Host{Mode: "none"}
				if j.tick(); j.Session != "idle" || j.view == snap || !strings.Contains(j.Mail[1], "作废") {
					t.Fatalf("停下以后该看见新代码、旧信写上作废：会话 %s，看的是 %+v，信 %+v", j.Session, j.view, j.Gate.Letter)
				}
				return
			case "end":
				task.Put(m.Path, append(line, []byte("\n{\"type\":\"end\",\"turn\":\"turn\"}\n")...), 0600)
				j.transcript(j.view)
				if j.Session != "grace" || j.Gate.Letter.State != "received" {
					t.Fatal("没有从结束记录补上接信")
				}
			case "stop":
				m.HookBorn++
				post("start")
				m.HookBorn = me.Born
			}
			post("stop")
			post("start")
			// The synchronous stop has now sampled the changed code.
			// A late start cannot restore the stale letter or count twice.
			if j.Session != "idle" || j.Gate.Letter.Tries != 1 || j.Gate.Letter.State != "void" || !strings.Contains(j.Mail[1], "作废") {
				t.Fatalf("记录补报或迟到钩子计数错误 %+v", j.Gate.Letter)
			}
		})
	}
}

func TestKnockMustMatchWholeNote(t *testing.T) {
	j := newJudge(t)
	j.record("step", facts{Code: "A"})
	l := j.Gate.Letter
	note := hook.Note(l)
	for _, bad := range []string{"我说" + note, note + "。", strings.Replace(note, "/1.md", "/2.md", 1), hook.Note(&gate.Letter{ID: l.ID, Knock: l.Knock + 1})} {
		j.prompt, j.Turn, j.TurnGen = bad, task.Token(), s10Gen
		j.confirmStart()
		if l.State != "knocked" || len(l.Used) > 0 {
			t.Fatalf("误认了 %q", bad)
		}
	}
}

func TestReopenEndsOldTurn(t *testing.T) {
	j := reopenWhileBusy(t)
	if !j.sweep(false, soon()) {
		t.Fatal("座位锁空着，平常的一眼却没收完")
	}
	got := replay(true)
	if got.Turn != "" || got.Session != "idle" || got.Gate.Letter.State != "new" || got.Reopen != "" {
		t.Fatalf("旧轮仍在占用会话 %+v", got.State)
	}
}

// reopenWhileBusy 一轮正开着，你关了开发那一格，又按了重开。
func reopenWhileBusy(t *testing.T) *runner {
	t.Helper()
	j := s4Judge(t)
	j.record("step", facts{Code: j.snapshot().Code})
	s10Seat(j, proc.Self())
	j.Transcript = task.Dir + "chat"
	t3Hook(j, task.Message{Op: "start", Turn: "a", Prompt: hook.Note(j.Gate.Letter)})
	if j.Turn != "a" || j.Gate.Letter.State != "received" {
		t.Fatalf("没摆成要验的样子：%s", v5Show(j))
	}
	task.Remove(hook.Path("dev", 1)) // 客户端没了
	at := nowMoment()
	j.record("hold", facts{ID: "dev", Moment: &at})
	j.record("ctl.reopen", facts{Message: &task.Message{Op: "reopen", Args: []string{"dev"}, Born: stampNow(), Boot: at.Boot}})
	if j.Reopen != "dev" {
		t.Fatalf("没摆成要验的样子：重开请求没收下（%q）", j.Reopen)
	}
	return j
}

func TestGraceSurvivesChat(t *testing.T) {
	j := s4Judge(t)
	j.record("step", facts{Code: j.snapshot().Code})
	s10Seat(j, proc.Self())
	j.Transcript = task.Dir + "chat"
	task.Put(j.Transcript, nil, 0o600)
	t3Hook(j, task.Message{Op: "start", Turn: "first", Prompt: "早先聊的"})
	t3Chat(j, `{"type":"start","turn":"first","prompt":"早先聊的"}`)
	t3Chat(j, `{"type":"end","turn":"first","how":"interrupted"}`)
	j.transcript(j.view)
	until := j.GraceUntil
	t3Hook(j, task.Message{Op: "start", Turn: "second", Prompt: "又聊一句"})
	t3Hook(j, task.Message{Op: "stop", Turn: "second"})
	got := replay(true)
	if got.Session != "grace" || got.Turn != "" || got.GraceUntil != until || until == 0 {
		t.Fatalf("聊天结束提前解除了等待：会话 %s，轮 %q，等到 %d，原来 %d", got.Session, got.Turn, got.GraceUntil, until)
	}
}

// 按了 Esc，还在等你说话，裁判重起：重新等满一整段。醒着的钟每次开机从头走，重启过电脑，上回记下的到期时刻是上一次开机的数，
// 照着它等，上次开机走了几天就要等几天，这中间不查也不敲门。
func TestGraceStartsOverAfterARestart(t *testing.T) {
	const grace = 600
	for _, c := range []struct {
		name            string
		reboot, stopped bool // stopped：停下的钩子也到了，这一轮已经结掉，还在等你说话
	}{{"只重起裁判", false, false}, {"重启过电脑", true, false}, {"停下的钩子到了，只重起裁判", false, true}, {"停下的钩子到了，重启过电脑", true, true}} {
		t.Run(c.name, func(t *testing.T) {
			j := s4Judge(t)
			v6Short(t)
			task.Config.MS.Grace = grace
			j.record("step", facts{Code: j.snapshot().Code})
			s10Seat(j, proc.Self())
			j.Transcript = task.Dir + "chat"
			task.Put(j.Transcript, nil, 0o600)
			t3Hook(j, task.Message{Op: "start", Turn: "first", Prompt: "早先聊的"})
			t3Chat(j, `{"type":"start","turn":"first","prompt":"早先聊的"}`)
			t3Chat(j, `{"type":"end","turn":"first","how":"interrupted"}`)
			j.transcript(j.view)
			if c.stopped {
				t3Hook(j, task.Message{Op: "stop", Turn: "first"})
			}
			if j.Session != "grace" || j.GraceUntil == 0 || (j.Turn == "") != c.stopped {
				t.Fatalf("没摆成：%s", v5Show(j))
			}
			time.Sleep(grace / 2 * time.Millisecond)
			if c.reboot { // 换了一次开机，上回那一次已经走了三天半
				path, n := task.Dir+"events.jsonl", 0
				log, err := os.ReadFile(path)
				task.Must(err)
				log = regexp.MustCompile(`"EndAt":(\d+)`).ReplaceAllFunc(log, func(b []byte) []byte {
					at, err := strconv.ParseInt(string(b[len(`"EndAt":`):]), 10, 64)
					task.Must(err)
					n++
					return fmt.Appendf(nil, `"EndAt":%d`, at+300_000_000)
				})
				if n == 0 {
					t.Skip("流水里不记醒着的钟了，没有上回的数可照着等")
				}
				log = bytes.ReplaceAll(log, []byte(nowMoment().Boot), []byte("上一次开机"))
				task.Must(os.WriteFile(path, log, 0o600))
			}
			back := replay(true)
			back.h = j.h
			back.bindMailbox()
			back.record("restart", facts{})
			since := time.Now()
			if back.Session != "grace" {
				t.Fatalf("没摆成：裁判一回来就不等了：%s", v5Show(back))
			}
			// 重新等的是活着的这一个自己数的，不改现状：再重放一遍，和它手里的一字不差。
			if again := string(task.JSON(replay(false).State)); again != string(task.JSON(back.State)) {
				t.Errorf("重起以后，活着的和重放出来的不一样：\n活着 %s\n重放 %s", task.JSON(back.State), again)
			}
			if !v6Until(back, func() bool { return back.Session != "grace" }) {
				t.Fatalf("等了 %v 还在等你说话，该只等 %d 毫秒", time.Since(since), grace)
			}
			if waited := time.Since(since); waited < grace*time.Millisecond {
				t.Errorf("裁判回来只等了 %v，没重新等满 %d 毫秒", waited, grace)
			}
		})
	}
}

// 第一声敲门还在路上，重敲的第二声先到。它改了代码、没交回执就停，信回到待送；还没轮到下一次看代码，
// 第一声到了。这时信是照旧代码写的，开始的钩子还挡着客户端，要先看一眼现在的代码，不能让它照旧信再干一轮。
// 代码在停下以前改的，停下那一眼就看见了；停下以后才改的，只有开始这一眼看得见。
func TestLateKnockAfterCodeChanged(t *testing.T) {
	for _, when := range []string{"没改", "停下以前", "停下以后"} {
		j := newJudge(t)
		task.Must(exec.Command("git", "init", "-q", task.Config.Tree).Run())
		path := task.Config.Tree + "/code"
		task.Put(path, []byte("before"), 0600)
		before := j.snapshot()
		d := facts{Code: before.Code, Table: before.Table}
		j.record("restart", facts{})
		j.record("step", d)
		id, first := j.Gate.Letter.ID, hook.Note(j.Gate.Letter)
		d.Lost = true
		j.record("step", d)
		second := hook.Note(j.Gate.Letter)
		me := proc.Self()
		me = s10Seat(j, me)
		fire := func(op, turn, note string) {
			saveIn(task.Dir+"in/"+task.Token()+".json", task.Message{Op: op, Launch: 1, SeatGen: s10Gen, PID: me.PID, HookPID: me.PID, HookBorn: me.Born, Session: "s", Path: task.Dir + "chat", Turn: turn, Prompt: note})
			j.input(task.Files("in"))
		}
		edit := func(now string) {
			if when == now {
				task.Put(path, []byte("after"), 0600)
			}
		}
		fire("start", "second", second)
		edit("停下以前")
		fire("stop", "second", "")
		edit("停下以后")
		// The live Stop hook has already observed edits made before it
		// returned. Later edits are first visible at the delayed start.
		want := "new"
		if when == "停下以前" {
			want = "void"
		}
		if first == second || j.Gate.Letter.ID != id || j.Gate.Letter.State != want || j.Gate.Letter.Tries != 1 {
			t.Fatalf("%s，迟到的敲门之前应是 %s，实际 %+v", when, want, j.Gate.Letter)
		}
		fire("start", "first", first)
		b, err := os.ReadFile(mailDir() + "inbox/" + task.Num(id) + ".md")
		task.Must(err)
		if valid := strings.Contains(string(b), "状态：有效"); valid != (when == "没改") {
			t.Errorf("代码什么时候改的：%s，照旧代码写的那封信却是：\n%s", when, b)
		}
	}
}

func TestCountCommittedEventsAcrossReplay(t *testing.T) {
	j := newJudge(t)
	j.record("restart", facts{})
	j.record("ctl.pause", facts{ID: "a", Message: &task.Message{Op: "pause"}})
	path := task.Dir + "events.jsonl"
	full := task.Events(false)
	if len(full) == 0 {
		t.Fatal("no durable records")
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	task.Must(err)
	_, err = file.WriteString(`{"seq":`)
	task.Must(err)
	task.Must(file.Close())
	for _, repair := range []bool{false, true} {
		back := replay(repair)
		if j.EventsBytes != int64(len(full)) || back.EventsBytes != j.EventsBytes || !bytes.Equal(task.JSON(j.State), task.JSON(back.State)) {
			t.Fatalf("live %d replay %d durable %d", j.EventsBytes, back.EventsBytes, len(full))
		}
		j = back
	}
	j.record("ctl.resume", facts{ID: "b", Message: &task.Message{Op: "resume"}})
	if j.EventsBytes <= int64(len(full)) || j.EventsBytes != int64(len(task.Events(false))) || j.EventsBytes != replay(false).EventsBytes {
		t.Fatal("new events after tail repair")
	}
}

func TestStopCountsOneAttemptWithoutDiscardingCurrentWork(t *testing.T) {
	for _, mode := range []string{"unchanged", "late"} {
		t.Run(mode, func(t *testing.T) {
			j := newJudge(t)
			task.Must(exec.Command("git", "init", "-q", task.Config.Tree).Run())
			j.record("restart", facts{})
			v := j.snapshot()
			j.record("step", facts{Code: v.Code, Table: v.Table})
			me := s10Seat(j, proc.Self())
			m := task.Message{PID: me.PID, Launch: 1, SeatGen: s10Gen, HookPID: me.PID, HookBorn: me.Born, Session: "s", Path: task.Dir + "chat"}
			post := func(op string) {
				m.Op, m.Born, m.Boot, m.ChatSize = op, stampNow(), stampBoot(), new(int64)
				j.receiveHook(m)
			}
			post("session")
			m.Turn, m.Prompt = "received", hook.Note(j.Gate.Letter)
			post("start")
			if mode == "late" {
				task.Put(task.Config.Tree+"/code", []byte("possibly a later turn"), 0600)
				m.HookBorn++
			}
			post("stop")
			if l := j.Gate.Letter; j.Session != "idle" || l.State != "new" || l.Tries != 1 {
				t.Fatalf("lost or double-counted a try: %+v", l)
			}
		})
	}
}

// A synchronous stop is the last instant at which the previous turn's
// snapshot is known to precede any writes by the next prompt.
func TestStopBarrierVoidsQueuedLetterBeforeAck(t *testing.T) {
	for _, change := range []string{"code", "cases", "unchanged", "no-barrier"} {
		t.Run(change, func(t *testing.T) {
			j := newJudge(t)
			task.Must(exec.Command("git", "init", "-q", task.Config.Tree).Run())
			j.record("restart", facts{})
			v := j.snapshot()
			j.record("step", facts{Code: v.Code, Table: v.Table})
			me := s10Seat(j, proc.Self())
			m := task.Message{PID: me.PID, Launch: 1, SeatGen: s10Gen, HookPID: me.PID, HookBorn: me.Born, Session: "s", Path: task.Dir + "chat"}
			post := func(op string) {
				m.Op, m.Born, m.Boot, m.ChatSize = op, stampNow(), stampBoot(), new(int64)
				// Simulate another transcript arriving in the same input batch,
				// before the judge records its next "look".
				j.receiveHook(m)
			}
			post("session")
			note := hook.Note(j.Gate.Letter)
			m.Turn, m.Prompt = "aside", "also adjust the label"
			post("start")
			switch change {
			case "cases":
				task.Put(task.Config.Tree+"/.fw/cases.json", []byte("{\"A\":\"test\"}"), 0600)
			case "code", "no-barrier":
				task.Put(task.Config.Tree+"/code", []byte("edit"), 0600)
			}
			if change == "no-barrier" {
				m.HookBorn++
			}
			post("stop")
			want := "knocked"
			if change == "cases" || change == "code" {
				want = "void"
			}
			if j.Gate.Letter.State != want || j.Turn != "" {
				t.Fatalf("at stop: got %+v, want %s, turn %q", j.Gate.Letter, want, j.Turn)
			}
			b := replay(false)
			if b.Gate.Letter.State != want || b.Mail[1] != j.Mail[1] {
				t.Fatal("replay lost the stop decision")
			}
			if want == "void" {
				path := mailDir() + "inbox/1.md"
				text, e := os.ReadFile(path)
				if e != nil || !strings.Contains(string(text), "作废") {
					t.Fatalf("late notice still actionable in %s: %q %v", path, text, e)
				}
			}
			line := task.JSON(map[string]string{"type": "start", "turn": "queued", "prompt": note})
			task.Put(m.Path, append(line, '\n'), 0600)
			j.transcript(j.currentView())
			if want == "knocked" {
				want = "received"
			}
			if j.Turn != "queued" || j.Gate.Letter.State != want {
				t.Fatalf("transcript arrived before hook, turn=%q letter=%+v", j.Turn, j.Gate.Letter)
			}
		})
	}
}

// A human decision restarts progress comparison, not the current client.
// Keep this independent of the Python printers used by the outer comparison.
func TestRevisedContractKeepsTheHigherClientUntilExplicitRestart(t *testing.T) {
	for _, choice := range []string{"keep", "fresh"} {
		t.Run(choice, func(t *testing.T) {
			j := newJudge(t)
			j.record("restart", facts{})
			stall := func() string {
				g := j.Gate
				g.Todo = nil // the previous instruction was acknowledged
				g.Last = &gate.Result{
					Key:   gate.Key{Segment: g.Segment, Contract: g.Contract, Code: "one"},
					Stage: "checks", Fails: []string{"k1"}, Judged: true,
				}
				want, risky := gatePreview(g, gate.Seen{Session: j.Session, Code: "one", NoUpgrade: j.atTop()})
				if risky == j.atTop() {
					t.Fatalf("wrong client replacement forecast: atTop=%t, action=%q", j.atTop(), want)
				}
				got := j.record("step", facts{Code: "one"})
				if got != want {
					t.Fatalf("forecast %s, got %s", want, got)
				}
				return got
			}
			if got := stall(); got != "upgrade" || j.Gate.Launch != 2 || !j.atTop() {
				t.Fatalf("first stall: %s, launch %d, tier %d", got, j.Gate.Launch, j.HigherLaunch)
			}
			j.Gate.ContractChanged(nil, gate.Seen{})
			j.record("restart", facts{})
			if j.Gate.Upgraded || !j.atTop() {
				t.Fatal("reset progress and actual client tier must be independent")
			}
			if got := stall(); got != "ask" || j.Gate.Wait == nil || j.Gate.Wait.Arg != "noprogress" || j.Gate.Launch != 2 {
				t.Fatalf("at top: %s %+v", got, j.Gate)
			}
			args := []string{task.Num(j.Gate.Wait.ID), choice, "reviewed"}
			j.record("ctl.decide", facts{ID: "decide", Message: &task.Message{Op: "decide", Args: args}})
			if j.Gate.Wait != nil || (choice == "keep" && (j.Gate.Launch != 2 || !j.atTop())) || (choice == "fresh" && (j.Gate.Launch != 3 || j.atTop())) {
				t.Fatalf("choice %s: %+v, tier %d", choice, j.Gate, j.HigherLaunch)
			}
		})
	}
}
