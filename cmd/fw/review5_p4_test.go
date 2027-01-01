package main

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 找回按了两次，两条都还不能答（对话记录这会儿读不了）：每条只管用一次。
// 往后一眼一眼地看，流水里不再添，客户端自己重开的次数也不许又清一遍。
func TestTwoWaitingFindsCountOnceEach(t *testing.T) {
	j := v5Seated(t)
	v5Looks(j, 1)
	at := stampNow()
	time.Sleep(time.Millisecond)
	for _, name := range []string{"a", "b"} {
		task.Save(task.Dir+"in/"+name+".json", bornAt(task.Message{Op: "find"}, at))
	}
	if j.issues == nil {
		j.issues = map[string]observation{}
	}
	look := func() {
		j.issues["对话记录"] = observation{count: 1, since: time.Now(), reason: "测试说读不了"} // 看不清：两条都先放着
		j.input(task.Files("in"))
	}
	look()
	if n := len(task.Files("in")); n != 2 {
		t.Fatalf("没摆成要验的样子：收件夹里还剩 %d 条，%s", n, v5Show(j))
	}
	size := func() int { b, _ := os.ReadFile(task.Dir + "events.jsonl"); return strings.Count(string(b), "\n") }
	before := size()
	j.Seats["dev"].Reopens = 3
	for range 5 {
		look()
	}
	if n := size() - before; n != 0 {
		t.Errorf("没有人再按，又看了 5 眼，流水多了 %d 行", n)
	}
	if n := j.Seats["dev"].Reopens; n != 3 {
		t.Errorf("没有人再按，自己重开过 3 次的，变成了 %d 次", n)
	}
}

// 裁判起得慢，过了十秒才能办事；ms.ready 定的是二十秒：找回得等到那时候，说好了，不能十秒一到就先走（docs/files.md 的 find T1、ready）。
func TestFindWaitsAsLongAsReadySays(t *testing.T) {
	j := newJudge(t)
	t.Setenv("FW_HOST", "none")
	j.h = host.FromEnv()
	j.h.Register()
	j.h.Save()
	defer func(ms int) { task.Config.MS.Ready = ms }(task.Config.MS.Ready)
	task.Config.MS.Ready = 20000
	task.Save(task.Dir+"spec.json", task.Config)
	lock := proc.MustLock(task.Dir+"run.lock", soon())
	defer lock.Close()
	me := proc.Self()
	r := proc.RunRecord{Record: me, Gen: "p1", JudgeGen: "j1", Since: task.Now()}
	judge := proc.Judge{Record: me, Parent: me, RunGen: r.Gen, Gen: r.JudgeGen}
	stop := judge.Listen()
	defer stop()
	judge.Enter("重放 events.jsonl")
	task.Save(task.Dir+"run.json", r)
	start, done, gone := time.Now(), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(gone)
		for {
			select {
			case <-done:
				return
			default:
			}
			ready := time.Since(start) > 11*time.Second
			judge.Answer(proc.Answer{Ready: ready, Phase: "重放 events.jsonl"}, 10*time.Millisecond)
			for _, p := range task.Files("in") {
				if ready {
					task.Reply(p, "")
				}
			}
		}
	}()
	why := func() (why any) {
		defer func() { why = recover() }()
		ctl("find", nil)
		return nil
	}()
	close(done)
	<-gone
	if why != nil {
		t.Errorf("裁判 11 秒后能办事，ms.ready 是 20 秒，找回等了 %s 就走了：%v", time.Since(start).Round(time.Second), why)
	}
}

// 一封信办完了就是往前走，不管这一轮是怎么收的尾：好好停下，刚停下就插话，停下的钩子没来就插话。
func TestALetterDoneIsProgressHoweverItsTurnEnds(t *testing.T) {
	for _, c := range []struct {
		name          string
		stopped, chat bool
	}{{"好好停下", true, false}, {"刚停下就插话", true, true}, {"停下的钩子没来就插话", false, true}} {
		t.Run(c.name, func(t *testing.T) {
			j := v5Seated(t)
			v5Looks(j, 1)
			l := *j.Gate.Letter
			was := j.Progress
			t3Hook(j, task.Message{Op: "start", Turn: "t1", Session: "s1", Prompt: hook.Note(&l)})
			t3Chat(j, `{"type":"start","turn":"t1","prompt":"信"}`)
			v5Looks(j, 1)
			if got := j.Gate.Letter; got.ID != l.ID || got.State != "received" || j.Progress != was {
				t.Fatalf("没摆成要验的样子：信该收下了、还没办完：%+v，往前走 %d 到 %d，%s", got, was, j.Progress, v5Show(j))
			}
			t3Edit("乙")
			t3Receipt(j)
			if c.stopped {
				t3Hook(j, task.Message{Op: "stop", Turn: "t1", Session: "s1"})
			}
			if c.chat {
				t3Hook(j, task.Message{Op: "start", Turn: "t2", Session: "s1", Prompt: "顺便聊一句"})
			}
			if !c.chat { // 没有插话的，停下以后下一眼才去认回执
				v5Looks(j, 1)
			}
			if got := j.Gate.Letter; got.ID != l.ID || got.State != "done" {
				t.Fatalf("没摆成要验的样子：信该办完了：%+v，%s", got, v5Show(j))
			}
			if j.Progress != was+1 {
				t.Errorf("信办完了，往前走该从 %d 到 %d，实际 %d（%v）", was, was+1, j.Progress, j.Progressed)
			}
			s4Same(t, j)
		})
	}
}

// 按下 find、resume 那一刻客户端已经没了，接着开的头一格是你要的，不算飞轮自己重开的。
// 那一刻还活着的，以后它自己没了，照常算一次。停没停着、为什么停着，都一样。
func TestOnlyTheOpenYouAskedForIsNotCounted(t *testing.T) {
	press := func(t *testing.T, j *runner, op string) {
		saveIn(task.Dir+"in/"+op+".json", task.Message{Op: op})
		j.soon()
		j.input(task.Files("in"))
	}
	opened := func(t *testing.T, j *runner, role string, gen task.Generation, want int) {
		t.Helper()
		for range 200 {
			if v5Looks(j, 1); !j.Seats[role].Gen.Matches(gen) {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if j.Seats[role].Gen.Matches(gen) {
			t.Fatalf("没摆成要验的样子：%s 那一格该重开了：%s", role, v5Show(j))
		}
		if n := j.Seats[role].Reopens; n != want {
			t.Errorf("%s 自己重开的次数该是 %d，实际 %d", role, want, n)
		}
		s4Same(t, j)
	}
	gone := proc.Record{PID: 99999999, Born: 1}
	for _, op := range []string{"resume", "find"} {
		for _, alive := range []bool{false, true} {
			t.Run(op+"/"+map[bool]string{false: "已经没了", true: "还活着"}[alive], func(t *testing.T) {
				j := v5Seated(t)
				client := s10Seat(j, r7Client(t))
				j.record("healthy", facts{ID: "dev", Gen: s10Gen})
				j.Seats["dev"].Reopens = 1
				if op == "resume" {
					t3Ask(t, j, "pause")
				}
				if !alive {
					s10Seat(j, gone)
				}
				press(t, j, op)
				if alive {
					v5Looks(j, 1)
					task.Check(client.Terminate(time.Now().Add(5 * time.Second)))
				}
				opened(t, j, "dev", s10Gen, map[bool]int{false: 0, true: 1}[alive])
			})
		}
	}
	t.Run("开发重开满了停着，规划还活着", func(t *testing.T) {
		j := v5Seated(t)
		task.Config.Plan.Command = []string{"true"}
		s10Seat(j, gone)
		j.record("healthy", facts{ID: "dev", Gen: s10Gen})
		j.record("launch", facts{ID: "plan", Gen: "plan1"})
		j.record("healthy", facts{ID: "plan", Gen: "plan1"})
		plan := r7Client(t)
		plan.SeatGen = "plan1"
		task.Save(hook.Path("plan", 1), proc.Client{Record: plan, Launch: 1, Healthy: true})
		m := nowMoment()
		j.record("reopen.limit", facts{ID: "dev", Gen: s10Gen, Moment: &m})
		if len(j.Held) != 1 || j.Held[0] != "startup" {
			t.Fatalf("没摆成要验的样子：该停在 startup 上：%s", v5Show(j))
		}
		time.Sleep(2 * time.Millisecond)
		press(t, j, "resume")
		opened(t, j, "dev", s10Gen, 0)
		task.Check(plan.Terminate(time.Now().Add(5 * time.Second)))
		opened(t, j, "plan", "plan1", 1)
	})
}

// 前一轮还在宽限里，一件事里就换到了后一轮，后一轮也已经停了：它等自己的那一段，不接着前一轮的数。
// 两种换法：后一轮的停下先到、开始后到；停下的钩子都没来，下一条钩子到时，一次从对话记录里读到后一轮的开始和结束。
func TestEachTurnWaitsItsOwnGrace(t *testing.T) {
	const grace = 1000
	for what, next := range map[string]func(t *testing.T, j *runner){
		"停下先到，开始后到": func(t *testing.T, j *runner) {
			t3Hook(j, task.Message{Op: "stop", Turn: "b", Session: "s1"})
			if j.Turn != "a" || j.Session != "grace" { // 别的轮的停下，不许把正在宽限里的这一轮结掉
				t.Fatalf("前一轮还没等满，后一轮的停下先到，该还是前一轮、还在宽限里：%s", v5Show(j))
			}
			t3Hook(j, task.Message{Op: "start", Turn: "b", Session: "s1", Prompt: "再聊"})
		},
		"从对话记录里一次读到": func(_ *testing.T, j *runner) {
			t3Chat(j, `{"type":"start","turn":"b","prompt":"再聊"}`)
			t3Chat(j, `{"type":"end","turn":"b","how":"done"}`)
			info, err := os.Stat(j.Transcript)
			task.Must(err)
			n := info.Size()
			t3Hook(j, task.Message{Op: "session", Session: "s1", ChatSize: &n})
		},
	} {
		t.Run(what, func(t *testing.T) {
			j := v5Seated(t)
			v6Short(t)
			task.Config.MS.Grace = grace
			t3Hook(j, task.Message{Op: "start", Turn: "a", Session: "s1", Prompt: "聊"})
			t3Chat(j, `{"type":"start","turn":"a","prompt":"聊"}`)
			t3Chat(j, `{"type":"end","turn":"a","how":"done"}`)
			v5Looks(j, 1)
			if j.Turn != "a" || j.Session != "grace" {
				t.Fatalf("没摆成要验的样子：前一轮该在宽限里：%s", v5Show(j))
			}
			time.Sleep(grace * 7 / 10 * time.Millisecond)
			next(t, j)
			since := time.Now()
			if j.Turn != "b" || j.Session != "grace" {
				t.Fatalf("没摆成要验的样子：该换到后一轮，也在宽限里：%s", v5Show(j))
			}
			s4Same(t, j)
			if !v6Until(j, func() bool { return j.Turn != "b" }) {
				t.Fatalf("等了 %v，后一轮还没结", time.Since(since))
			}
			if waited := time.Since(since); waited < grace*time.Millisecond {
				t.Errorf("后一轮只等了 %v，该等满它自己的 %d 毫秒", waited, grace)
			}
		})
	}
}

// 裁判好好在场、能办事，按 find 就是说一声好：不等它把那一条办完，也不把它当时看见的带出来。裁判照样数得到你按过一次。
// 两种：对话记录这会儿看不清；刚答完能办事，就去看一眼代码，仓库大，要看十几秒。
func TestPlainFindDoesNotWaitForWhatTheJudgeCannotSee(t *testing.T) {
	for _, what := range []string{"对话记录看不清", "正看着一眼很慢的"} {
		t.Run(what, func(t *testing.T) {
			j := v5Seated(t)
			j.h.Save()
			me := proc.Self()
			r := proc.RunRecord{Record: me, Gen: "p1", JudgeGen: "j1", Since: task.Now()}
			judge := proc.Judge{Record: me, Parent: me, RunGen: r.Gen, Gen: r.JudgeGen}
			stop := judge.Listen()
			defer stop()
			judge.Enter("收件")
			judge.Recover()
			task.Save(task.Dir+"run.json", r)
			if j.issues == nil {
				j.issues = map[string]observation{}
			}
			done, gone := make(chan struct{}), make(chan struct{})
			go func() {
				defer close(gone)
				for {
					if what == "对话记录看不清" {
						j.issues["对话记录"] = observation{count: 1, since: time.Now(), reason: "测试说读不了"}
					} else if len(task.Files("in")) != 0 { // 那一条到的时候，正在看
						select {
						case <-done:
						case <-time.After(14 * time.Second):
						}
					}
					j.input(task.Files("in"))
					judge.Answer(proc.Answer{Ready: true}, 10*time.Millisecond)
					select {
					case <-done:
						j.input(task.Files("in"))
						return
					default:
					}
				}
			}()
			start := time.Now()
			said, why := func() (said string, why any) {
				defer func() { why = recover() }()
				return ctl("find", nil), nil
			}()
			took := time.Since(start)
			close(done)
			<-gone
			if why != nil || said != "" || took > 5*time.Second {
				t.Errorf("裁判在场、能办事，按 find 该马上说好；等了 %v，说的是 %q，没成的原因 %v", took.Round(time.Millisecond), said, why)
			}
			if n := strings.Count(string(task.Events(false)), `"user.retry"`); n != 1 {
				t.Errorf("按了一次 find，裁判该数到一次，流水里有 %d 次", n)
			}
			for _, dir := range []string{"in", "out"} {
				if left := task.Files(dir); len(left) != 0 {
					t.Errorf("没人等的那一条，办完不该留东西，%s 里还有 %v", dir, left)
				}
			}
		})
	}
}

// 客户端自己重开满了，停着等你：裁判答“就绪”不止一处，哪一处答的都要带上为什么停着，find 才说得出。
// 先问好、等在那儿，再起裁判真的主循环：接住这一问的，总是它去看代码以前的那一处。
func TestEveryReadyAnswerSaysWhyTheClientIsNotReopened(t *testing.T) {
	j := t3Page(t)
	gone := proc.Self()
	gone.Born--
	s10Seat(j, gone)
	j.record("healthy", facts{ID: "dev", Gen: s10Gen})
	m := nowMoment()
	j.record("reopen.limit", facts{ID: "dev", Gen: s10Gen, Moment: &m})
	if !slices.Equal(j.Held, []string{"startup"}) || !strings.Contains(j.StartupLine, "没往前走") || j.Problem != "" {
		t.Fatalf("没摆成要验的样子：该停在 startup 上，说得出为什么：%s", v5Show(j))
	}
	task.Config.MS.Run = 600_000 // 问的人多等一会儿，等得到裁判起来
	status := &proc.Judge{Record: proc.Self(), Gen: "j1"}
	defer status.Listen()()
	status.Enter("启动裁判")
	path := task.Post("in/probe/", task.Message{Op: "probe", JudgeGen: "j1"})
	time.Sleep(300 * time.Millisecond) // 旁听的二十毫秒看一眼，这时已经接了这一问、在等裁判答
	ended := make(chan error, 1)
	go func() { ended <- task.Try(func() { judge(os.Getppid(), status) }) }()
	defer func() {
		saveIn(task.Dir+"in/retire.json", task.Message{Op: "retire", Sender: proc.Self(), JudgeGen: "j1"})
		select {
		case <-ended:
		case <-time.After(time.Minute):
			t.Error("请它退场，裁判一分钟还没退")
		}
	}()
	var a proc.Answer
	for end := time.Now().Add(20 * time.Second); !task.Read(task.ReplyPath(path), &a); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("二十秒没等到裁判答话")
		}
	}
	if !a.Ready {
		t.Fatalf("没摆成要验的样子：该是裁判答的就绪：%+v", a)
	}
	if !strings.Contains(a.Phase, "没往前走") {
		t.Errorf("停着等你，裁判答就绪却没说为什么：%q，现状里写着 %q", a.Phase, j.StartupLine)
	}
}
