package main

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 问题、申诉归这一次启动，不归哪个会话；办没办过只认那一份文件（设备号、文件号、大小、修改时间），编号只是个标签。

// v5Seat 等裁判自己把开发那一格开出来（收旧组、记分界都走正式的路），再替客户端登记。
func v5Seat(t *testing.T, j *runner) {
	t.Helper()
	old := j.Seats["dev"].Gen
	for range 8 {
		if v5Looks(j, 1); j.Seats["dev"].Gen != "" && !j.Seats["dev"].Gen.Matches(old) {
			break
		}
	}
	gen := j.Seats["dev"].Gen
	if gen == "" || gen.Matches(old) {
		t.Fatalf("新座位开不出来：代号 %q，%s", gen, v5Show(j))
	}
	r := proc.Self()
	r.SeatGen = gen
	task.Save(hook.Path("dev", j.Gate.Launch), proc.Client{Record: r, Launch: j.Gate.Launch, Healthy: true})
}

// v5Say 现在这一代客户端里的钩子说了一句。
func v5Say(j *runner, session, op string) {
	me := proc.Self()
	path := task.Dir + "chat-" + session
	if _, err := os.Stat(path); os.IsNotExist(err) {
		task.Put(path, nil, 0o600)
	}
	saveIn(task.Dir+"in/"+task.Token()+".json", task.Message{Op: op, Session: session, Path: path, Launch: j.Gate.Launch, SeatGen: j.Seats["dev"].Gen,
		PID: me.PID, HookPID: me.PID, HookBorn: me.Born})
	j.soon()
	j.input(task.Files("in"))
}

// v5Taken 这一份正在办：题摆给你了，或者申诉在核对。
func v5Taken(j *runner, kind, text string) bool {
	if kind == "question" {
		return j.Gate.Wait != nil && j.Gate.Wait.Kind == "question" && j.Question.Question == text
	}
	return j.Stage == "verify" && j.Dispute.Evidence == text
}

// v5Finish 把正在办的那一份办完。
func v5Finish(t *testing.T, j *runner, kind string) {
	t.Helper()
	if kind == "question" {
		t3Ask(t, j, "answer", task.Num(j.Gate.Wait.ID), "好")
	} else {
		j.record("verify.result", facts{Code: j.view.Code, Table: j.view.Table, Result: &result{Proof: "不成立"}})
	}
	r5Look(j)
	if j.Gate.Wait != nil || j.Stage != "" {
		t.Fatalf("没摆成要验的样子：那一份该办完了，%s", v5Show(j))
	}
}

// 启动号没变，怎么换会话、换座位，没办的都还在，照常办。
var v5Moves = map[string]func(t *testing.T, j *runner){
	"没换（对照）":  func(*testing.T, *runner) {},
	"同一格换了会话": func(_ *testing.T, j *runner) { v5Say(j, "s2", "session") },
	"换了又切回来":  func(_ *testing.T, j *runner) { v5Say(j, "s2", "session"); v5Say(j, "s1", "session") },
	"关格再开": func(t *testing.T, j *runner) {
		task.Save(hook.Path("dev", 1), proc.Client{Record: proc.Record{PID: 99999999, Born: 1, SeatGen: j.Seats["dev"].Gen}, Launch: 1, Healthy: true})
		v5Seat(t, j)
	},
}

func TestSessionChangeKeepsRequests(t *testing.T) {
	for what, move := range v5Moves {
		for _, kind := range []string{"question", "dispute"} {
			t.Run(what+"/"+kind, func(t *testing.T) {
				j := v5Seated(t)
				if what != "关格再开" { // 暂停着，没办；关格再开的那种，暂停时裁判不开格
					t3Ask(t, j, "pause")
				}
				v5Write(j, kind, "q1", "原来写的")
				if what != "关格再开" {
					r5Look(j)
				}
				move(t, j)
				if what != "关格再开" {
					t3Ask(t, j, "resume")
				}
				r5Look(j)
				if !v5Taken(j, kind, "原来写的") {
					t.Fatalf("没办的那一份没有照办：%s", v5Show(j))
				}
				s4Same(t, j)
			})
		}
	}
	t.Run("申诉正在核对", func(t *testing.T) {
		j := v5Seated(t)
		v5Write(j, "dispute", "d1", "原来写的")
		r5Look(j)
		v5Say(j, "s2", "session")
		r5Look(j)
		if !v5Taken(j, "dispute", "原来写的") {
			t.Fatalf("换了会话，核对就停了：%s", v5Show(j))
		}
		j.record("verify.result", facts{Code: j.view.Code, Table: j.view.Table, Result: &result{Proof: "成立"}})
		r5Look(j)
		if w := j.Gate.Wait; w == nil || w.Kind != "appeal" {
			t.Errorf("核对完了，没送去评审：%s", v5Show(j))
		}
	})
	t.Run("已经摆给你的题（对照）", func(t *testing.T) {
		j := v5Seated(t)
		v5Write(j, "question", "q1", "原来写的")
		r5Look(j)
		wait := j.Gate.Wait
		v5Say(j, "s2", "session")
		r5Look(j)
		if wait == nil || j.Gate.Wait == nil || j.Gate.Wait.ID != wait.ID {
			t.Errorf("规格在等你答的题，换会话不动它：%s", v5Show(j))
		}
	})
}

// 办过一份以后，编号一样的又来：另写的就是新的一件，不管内容变没变、换没换会话；原来那份还在原处，不再办一次。
func TestRequestIsTheFileNotItsID(t *testing.T) {
	for what, next := range map[string]string{"原样留着（对照）": "", "同号不同文": "第二份", "同号同文，重写了一遍": "头一份", "同号同文、时间也一样，换了一份文件": "头一份"} {
		for how, move := range v5Moves {
			for _, kind := range []string{"question", "dispute"} {
				t.Run(what+"/"+how+"/"+kind, func(t *testing.T) {
					j := v5Seated(t)
					v5Write(j, kind, "q1", "头一份")
					r5Look(j)
					if !v5Taken(j, kind, "头一份") {
						t.Fatalf("没摆成要验的样子：%s", v5Show(j))
					}
					v5Finish(t, j, kind)
					move(t, j)
					if next != "" {
						path := mailDir() + kind + ".json"
						was, _ := os.Stat(path)
						v5Write(j, kind, "q1", next)
						if strings.Contains(what, "时间也一样") && was != nil { // 大小、时间都认不出，只有文件号不同
							task.Must(os.Chtimes(path, was.ModTime(), was.ModTime()))
						}
					}
					err := task.Try(func() { r5Look(j) })
					if got := v5Taken(j, kind, next); err != nil || got != (next != "") || next == "" && (j.Gate.Wait != nil || j.Stage != "") {
						t.Fatalf("当成新的办了=%v，该是 %v：%v，%s", got, next != "", err, v5Show(j))
					}
					s4Same(t, j)
				})
			}
		}
	}
}

// 还没办的那一份改写了、挪走了：按现在盘上的来。
func TestPendingRequestFollowsTheFile(t *testing.T) {
	for _, kind := range []string{"question", "dispute"} {
		for what, next := range map[string]string{"改写": "改过的", "挪走": ""} {
			t.Run(kind+"/"+what, func(t *testing.T) {
				j := v5Seated(t)
				if kind == "question" {
					t3Ask(t, j, "pause")
				}
				v5Write(j, kind, "q1", "头一遍")
				r5Look(j)
				if kind == "dispute" && !v5Taken(j, kind, "头一遍") {
					t.Fatalf("没摆成要验的样子：该在核对，%s", v5Show(j))
				}
				if next != "" {
					v5Write(j, kind, "q1", next)
				} else {
					task.Must(os.Remove(mailDir() + kind + ".json"))
				}
				if kind == "question" {
					t3Ask(t, j, "resume")
				}
				err := task.Try(func() { r5Look(j) })
				if next == "" && (err != nil || j.Gate.Wait != nil || j.Stage != "") || next != "" && (err != nil || !v5Taken(j, kind, next)) {
					t.Errorf("盘上现在是 %q，办的不是它：%v，%s", next, err, v5Show(j))
				}
				s4Same(t, j)
			})
		}
	}
	t.Run("核对完了，答完前面的题再改写", func(t *testing.T) { // 旧结论说的是旧证据，不能替新的那份送去评审
		j := v5Seated(t)
		v5Write(j, "dispute", "d1", "头一遍")
		r5Look(j)
		v5Write(j, "question", "q1", "先问一句")
		j.record("verify.result", facts{Code: j.view.Code, Table: j.view.Table, Result: &result{Proof: "成立"}})
		r5Look(j)
		if !v5Taken(j, "question", "先问一句") {
			t.Fatalf("没摆成要验的样子：%s", v5Show(j))
		}
		t3Ask(t, j, "answer", task.Num(j.Gate.Wait.ID), "好")
		v5Write(j, "dispute", "d1", "改过的")
		if err := task.Try(func() { r5Look(j) }); err != nil || !v5Taken(j, "dispute", "改过的") {
			t.Errorf("改写过的申诉没有重新核对：%v，%s", err, v5Show(j))
		}
	})
}

// 读不懂的一份：连着三回点名，停下来叫你。两条出路都走得通，不用再按继续：重写一份，或者挪走。
func TestUnreadableRequestHasTwoWaysOut(t *testing.T) {
	for _, kind := range []string{"question", "dispute"} {
		for what, bad := range map[string]string{"写了一半": `{"id":"q1","contr`, "缺约定版本": `{"id":"q1","question":"?","issue":"x","evidence":"?"}`} {
			for out, next := range map[string]string{"重写": "改好的", "挪走": ""} {
				t.Run(kind+"/"+what+"/"+out, func(t *testing.T) {
					j := v5Seated(t)
					path := mailDir() + kind + ".json"
					s, until := bpJudge(t, j)
					until("起来了", func() bool { return s.Session == "idle" })
					task.Put(path, []byte(bad), 0o600)
					until("点名停下来", func() bool { return slices.Contains(s.Held, "read") && strings.Contains(s.Problem, path) })
					if next != "" {
						v5Write(j, kind, "q1", next)
					} else {
						task.Must(os.Remove(path))
					}
					until(out+"以后自己接着走", func() bool {
						return len(s.Held) == 0 && s.Problem == "" && (next == "" || bpTaken(s, kind, next))
					})
					if n := len(v5Events("readable", path)); n != 1 {
						t.Errorf("解开的那一下该在流水里记一条，记了 %d 条", n)
					}
				})
			}
		}
	}
}

// 文件好了，只撤它自己引起的那一项停：你按的暂停还在；另一份也读不懂，就还停着，点名的是还没好的那一份。
func TestFixingOneFileLiftsOnlyItsOwnPause(t *testing.T) {
	const bad = `{"id":"q1","contr`
	type loop struct {
		*published
		until func(what string, done func() bool)
	}
	setup := func(t *testing.T, files ...string) (*runner, loop) {
		j := v5Seated(t)
		s, until := bpJudge(t, j)
		until("起来了", func() bool { return s.Session == "idle" })
		for _, f := range files {
			task.Put(mailDir()+f+".json", []byte(bad), 0o600)
		}
		until("停下来", func() bool { return slices.Contains(s.Held, "read") })
		return j, loop{s, until}
	}
	press := func(s loop, op string) {
		path := task.Dir + "in/" + task.Token() + ".json"
		saveIn(path, task.Message{Op: op})
		s.until("收下 "+op, func() bool { done, _ := task.Replied(path); return done })
	}
	t.Run("你也按了暂停", func(t *testing.T) {
		j, s := setup(t, "question")
		press(s, "pause")
		v5Write(j, "question", "q1", "改好的")
		s.until("只剩你按的暂停", func() bool { return slices.Equal(s.Held, []string{"user"}) && s.Problem == "" })
		if s.Gate.Wait != nil {
			t.Errorf("你按的暂停还在，不该往下走：%+v", s.Gate.Wait)
		}
		press(s, "resume")
		s.until("改好的题摆出来", func() bool { return bpTaken(s.published, "question", "改好的") })
	})
	t.Run("另一份也读不懂", func(t *testing.T) {
		j, s := setup(t, "question", "dispute")
		v5Write(j, "question", "q1", "改好的")
		other := mailDir() + "dispute.json"
		s.until("还停着，点名申诉那一份", func() bool { return slices.Contains(s.Held, "read") && strings.Contains(s.Problem, other) })
		v5Write(j, "dispute", "d1", "也改好了")
		s.until("两份都好了，先摆题", func() bool { return len(s.Held) == 0 && bpTaken(s.published, "question", "改好的") })
	})
}

// v5Events 流水里这一种、并且提到这几样的有哪几条。
func v5Events(kind string, has ...string) (found []string) {
	for line := range strings.Lines(string(task.Events(false))) {
		if strings.Contains(line, `"kind":"`+kind+`"`) && !slices.ContainsFunc(has, func(s string) bool { return !strings.Contains(line, s) }) {
			found = append(found, line)
		}
	}
	return
}

// 核对到一半的申诉被顶替、被挪走，不能悄悄没了：流水里记一条，哪一份、被哪一份顶替、核对到哪一步。
func TestReplacedDisputeLeavesARecord(t *testing.T) {
	for what, proved := range map[string]string{"正在核对": "", "核对完了，题还摆在前面": "成立"} {
		for _, next := range []string{"d2", ""} {
			t.Run(fmt.Sprintf("%s/换成%q", what, next), func(t *testing.T) {
				j := v5Seated(t)
				v5Write(j, "dispute", "d1", "头一条")
				r5Look(j)
				has := []string{`"d1"`}
				if proved != "" {
					v5Write(j, "question", "q1", "先问一句")
					j.record("verify.result", facts{Code: j.view.Code, Table: j.view.Table, Result: &result{Proof: proved}})
					r5Look(j)
					has = append(has, proved)
				}
				if next != "" {
					v5Write(j, "dispute", next, "第二条")
					if proved == "" { // 题摆着的时候只看文件换没换，不读里面：新的编号那时还不知道
						has = append(has, `"d2"`)
					}
				} else {
					task.Must(os.Remove(mailDir() + "dispute.json"))
				}
				for range 3 {
					r5Look(j)
				}
				if n := len(v5Events("dispute.replaced")); n != 1 || len(v5Events("dispute.replaced", has...)) != 1 {
					t.Errorf("该记一条，写着 %v；记了 %d 条：%s", has, n, v5Events("dispute.replaced"))
				}
				if proved == "" && next != "" && !v5Taken(j, "dispute", "第二条") {
					t.Errorf("该核对第二条：%s", v5Show(j))
				}
				s4Same(t, j)
			})
		}
	}
}

// 一轮停下时没有回执，盘上有一份还没办过的问题或申诉，就算有交代，读不读得懂都算；办过的那份还在原处，不算。
func TestTurnWithPendingRequestIsAccounted(t *testing.T) {
	for what, c := range map[string]struct {
		put   func(j *runner)
		tries int
	}{
		"什么都没有（对照）": {func(*runner) {}, 1},
		"好好的一份":     {func(j *runner) { v5Write(j, "question", "q1", "问一句") }, 0},
		"写了一半的":     {func(*runner) { task.Put(mailDir()+"dispute.json", []byte(`{"id":"d1","contr`), 0o600) }, 0},
		"办过的还在":     {nil, 1},
	} {
		t.Run(what, func(t *testing.T) {
			j := v5Seated(t)
			if c.put == nil {
				v5Write(j, "dispute", "d1", "头一份")
				r5Look(j)
				v5Finish(t, j, "dispute")
			}
			r5Look(j)
			l := j.Gate.Letter
			if l == nil || l.State != "knocked" {
				t.Fatalf("没摆成要验的样子：该有一封敲过的信，%+v", l)
			}
			id := l.ID
			t3Hook(j, task.Message{Op: "start", Session: "s1", Turn: "t1", Prompt: hook.Note(l)})
			if c.put != nil {
				c.put(j)
			}
			err := task.Try(func() { t3Hook(j, task.Message{Op: "stop", Session: "s1", Turn: "t1"}) })
			if l = j.Gate.Letter; l == nil || l.ID != id || l.Tries != c.tries || j.Turn != "" {
				t.Errorf("没回执的次数该是 %d：%v，信 %s，%s", c.tries, err, fmt.Sprintf("%+v", l), v5Show(j))
			}
		})
	}
}

// 读不懂的那一份停下来以后，又被写成另一份读不懂的：认的是哪一份、话里说的是什么，都要随流水恢复，重放出来和活着时一样。
func TestStillBrokenIsWrittenDown(t *testing.T) {
	j := v5Seated(t)
	path := mailDir() + "question.json"
	s, until := bpJudge(t, j)
	until("起来了", func() bool { return s.Session == "idle" })
	task.Put(path, []byte(`{"id":"半份`), 0o600)
	until("读不懂停下来", func() bool { return slices.Contains(s.Held, "read") })
	first := string(task.JSON(s.BadFiles))
	task.Put(path, []byte(`{"id":"另写了一份，还是没写完`), 0o600)
	until("看见换成了另一份坏的", func() bool { return len(s.BadFiles) == 1 && string(task.JSON(s.BadFiles)) != first })
	if again := replay(false); again.Problem != s.Problem || string(task.JSON(again.BadFiles)) != string(task.JSON(s.BadFiles)) {
		t.Errorf("重放出来的不一样：\n活着 %s %s\n重放 %s %s", s.Problem, task.JSON(s.BadFiles), again.Problem, task.JSON(again.BadFiles))
	}
	task.Put(path, []byte(`{"id":"q9","contract":1,"question":"写好了？"}`), 0o600)
	until("写好了自己接着走、摆给你", func() bool { return bpTaken(s, "question", "写好了？") })
}
