package main

import (
	"bytes"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// bnBacklog 往记录后面垫 n 眼才读得完的一大截，最后是 lines。
func bnBacklog(j *runner, looks int, lines ...string) {
	f, err := os.OpenFile(j.Transcript, os.O_APPEND|os.O_WRONLY, 0o600)
	task.Must(err)
	line := slices.Concat([]byte(`{"type":"say","text":"`), bytes.Repeat([]byte("x"), 1<<20), []byte("\"}\n"))
	for range looks * task.ChatLimit >> 20 {
		_, err = f.Write(line)
		task.Must(err)
	}
	for _, l := range lines {
		_, err = f.WriteString(l + "\n")
		task.Must(err)
	}
	task.Must(f.Close())
}

const bnBusy = `{"type":"start","turn":"t9","prompt":"正干着"}`

// 对话记录一眼没读到头，这一眼就不许下放行的结论：没读到的那一截里可能有一轮正干着。
// 接着一眼一眼读，读到头再说；这中间不算出错，停不下来，也不用你管。
func TestNothingIsReleasedBeforeTheTranscriptIsReadToTheEnd(t *testing.T) {
	for what, c := range map[string]struct {
		open  func(t *testing.T) *runner
		press func(j *runner)      // 平常的那几眼之外还做什么
		gone  func(j *runner) bool // 放行了没有
	}{
		"按合并":    {t3Page, func(j *runner) { bnPress(j, "merge") }, func(j *runner) bool { return j.Gate.Done }},
		"按返工":    {t3Page, func(j *runner) { bnPress(j, "rework", "再改改") }, func(j *runner) bool { return len(j.Gate.Rework) > 0 }},
		"评审出了结果": {bnReview, func(*runner) {}, func(j *runner) bool { return j.Gate.Wait != nil }},
	} {
		t.Run(what, func(t *testing.T) {
			j := c.open(t)
			bnBacklog(j, 6, bnBusy)
			c.press(j)
			for looks := 0; j.Chats[j.Transcript].Offset < r7Size(j.Transcript); looks++ {
				if looks > 12 {
					t.Fatalf("看了 %d 眼还没读到头：读到 %d，一共 %d：%s", looks, j.Chats[j.Transcript].Offset, r7Size(j.Transcript), v5Show(j))
				}
				if v5Looks(j, 1); c.gone(j) {
					t.Fatalf("才读到 %d，一共 %d，就放行了：%s", j.Chats[j.Transcript].Offset, r7Size(j.Transcript), v5Show(j))
				}
				if j.Gate.Paused || j.Problem != "" {
					t.Fatalf("没读完不是毛病，不该停：%s", v5Show(j))
				}
			}
			if v5Looks(j, 1); c.gone(j) || j.Session != "busy" {
				t.Errorf("读到头了，有一轮正干着，该在忙、没放行：%s", v5Show(j))
			}
		})
	}
}

// bnReview 走到评审跑着，结果还没收：下一眼就该摆交付页。
func bnReview(t *testing.T) *runner {
	t.Helper()
	j := s4Judge(t)
	fw, err := r5Fw()
	task.Must(err)
	task.Self = fw // s4Judge 收场时还回去
	job := func(result string) []string {
		return []string{"/bin/sh", "-c", `echo '` + result + `' > "$FW_OUT/result.json"`}
	}
	task.Config.Check, task.Config.Review = job(`{"fails":[]}`), job(`{"open":[]}`)
	s10Seat(j, proc.Self())
	j.Transcript = task.Dir + "chat"
	task.Put(j.Transcript, []byte(`{"type":"say"}`+"\n"), 0o600)
	task.Save(task.Dir+"judge.json", proc.Judge{Record: proc.Self(), Gen: "j1"})
	task.Put(task.Config.Tree+"/code", []byte("A"), 0o600)
	v := j.snapshot()
	j.record("step", facts{Code: v.Code, Table: v.Table})
	task.Save(task.Mail("done/"+task.Num(j.Gate.Letter.ID)+".json"), map[string]any{"letter": j.Gate.Letter.ID, "how": "changed"})
	for end := time.Now().Add(60 * time.Second); j.job == nil || j.job.Kind != "review" || !j.job.Done(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) || len(j.Held) != 0 {
			t.Fatalf("没摆成要验的样子：走不到评审：%s", v5Show(j))
		}
		if j.job == nil || j.job.Kind != "review" {
			j.tick()
		}
	}
	return j
}

func bnPress(j *runner, op string, more ...string) {
	saveIn(task.Dir+"in/"+task.Token()+".json", task.Message{Op: op, Args: append([]string{task.Num(j.Gate.Wait.ID)}, more...)})
}

// 办一条钩子以前，要先读到它看见的那个长度。一眼读不到那儿，这条钩子就先留着：先办了它，前面几行后读到，已经过去的一轮会把正干着的一轮顶掉。
func TestAHookWaitsForTheLinesBeforeIt(t *testing.T) {
	j := v5Seated(t)
	v5Looks(j, 1)
	bnBacklog(j, 2, `{"type":"start","turn":"t1","prompt":"早先那一句"}`, `{"type":"end","turn":"t1","how":"done"}`)
	t3Hook(j, task.Message{Op: "start", Session: "s1", Turn: "t2", Prompt: hook.Note(j.Gate.Letter)})
	for range 6 {
		v5Looks(j, 1)
		if j.Gate.Paused || j.Problem != "" {
			t.Fatalf("没读完不是毛病，不该停：%s", v5Show(j))
		}
	}
	if j.Session != "busy" || j.Turn != "t2" {
		t.Errorf("t2 正干着，该在忙：读到 %d，一共 %d：%s", j.Chats[j.Transcript].Offset, r7Size(j.Transcript), v5Show(j))
	}
}

// A changed prefix on one path cannot discard the rows before a live
// start on a different path. Read those rows in order, even across polls.
func TestAChangedTranscriptDoesNotReorderTheNextFile(t *testing.T) {
	for _, chunks := range []int{0, 1} {
		t.Run(task.Num(chunks), func(t *testing.T) {
			j := v5Seated(t)
			path := j.Transcript
			t3Chat(j, `{"type":"start","turn":"first","prompt":"begin"}`)
			j.transcript(j.view)
			t3Hook(j, task.Message{Op: "stop", Turn: "first", Session: "s1"})
			if j.Turn != "" || j.First || j.Chats[path].Offset == 0 {
				t.Fatalf("did not establish a prior turn on the old path: %s", v5Show(j))
			}
			task.Put(path, nil, 0o600)
			next := task.Dir + "replacement"
			task.Put(next, nil, 0o600)
			bnBacklog(&runner{State: &task.State{Transcript: next}}, chunks,
				`{"type":"start","turn":"previous","prompt":"earlier"}`,
				`{"type":"end","turn":"previous","how":"interrupted"}`)
			v6Post(j, task.Message{Op: "start", Turn: "live", Session: "s1", Prompt: "next"}, next, 1, true)
			if chunks != 0 && (len(task.Files("in")) != 1 || j.Turn != "" || j.Transcript != path) {
				t.Fatal("advanced past unread rows")
			}
			for range 4 {
				j.soon()
				j.input(task.Files("in"))
				if len(task.Files("in")) == 0 {
					break
				}
			}
			if len(task.Files("in")) != 0 || j.Chats[next].Offset != r7Size(next) || j.Chats[next].Digest == "" {
				t.Fatalf("start and its preceding rows must commit together, got %+v", j.Chats[next])
			}
			j.transcript(j.view)
			if j.Session != "busy" || j.Turn != "live" || j.Transcript != next {
				t.Fatalf("preceding rows displaced the live turn: %s", v5Show(j))
			}
			s4Same(t, j)
		})
	}
}

// “按键放开的，只是按下那一刻已经停着的”，找回是例外：没收完的那几个进程引起的停，按得再早，这一回真收成了就撤，停着的原因已经不在了；收不成，停和原因都留着。
func TestFindLiftsTheLeftoverStopOnlyWhenItIsGone(t *testing.T) {
	for _, late := range []bool{true, false} {
		for _, gone := range []bool{true, false} {
			t.Run(map[bool]string{true: "停以前按的才送到", false: "停了以后按的"}[late]+map[bool]string{true: "，重收成了", false: "，还收不掉"}[gone], func(t *testing.T) {
				j := s4Judge(t)
				bad := task.Dir + "jobs/left.json"
				at := stampNow()
				time.Sleep(time.Millisecond)
				task.Put(bad, []byte("{"), 0o600) // 登记坏了，说不准进程还在不在：收不掉
				j.recoverGroups()
				if !slices.Contains(j.Held, "jobs") || !j.Cleanup || j.Problem == "" {
					t.Fatalf("没摆成要验的样子：%s，还没收完=%v", v5Show(j), j.Cleanup)
				}
				if gone {
					task.Must(os.Remove(bad))
				}
				if time.Sleep(time.Millisecond); !late {
					at = stampNow()
				}
				task.Save(task.Dir+"in/f.json", bornAt(task.Message{Op: "find"}, at))
				j.soon()
				j.input(task.Files("in"))
				if held := slices.Contains(j.Held, "jobs"); held == gone || j.Cleanup == gone || gone == strings.Contains(j.Problem, "left.json") {
					t.Errorf("还停着=%v，还没收完=%v，原因 %q", held, j.Cleanup, j.Problem)
				}
				if again := r5Next(j); slices.Contains(again.Held, "jobs") == gone || again.Problem != j.Problem {
					t.Errorf("换了裁判以后不一样：%s", v5Show(again))
				}
			})
		}
	}
}

func bnHook(j *runner) string {
	me := proc.Self()
	p := task.Dir + "in/a.json"
	saveIn(p, task.Message{Op: "start", Turn: "t9", Prompt: "正干着", Session: "s", Launch: 1, SeatGen: s10Gen, PID: me.PID, HookPID: me.PID, HookBorn: me.Born, Path: j.Transcript})
	time.Sleep(time.Millisecond)
	return p
}

func bnMB(j *runner, mb int) {
	f, _ := os.OpenFile(j.Transcript, os.O_APPEND|os.O_WRONLY, 0o600)
	line := slices.Concat([]byte(`{"type":"say","text":"`), bytes.Repeat([]byte("x"), 1<<20), []byte("\"}\n"))
	for range mb {
		f.Write(line)
	}
	f.Close()
}

// 开始的钩子还没办完：对话记录没读到位、问题写了半份、记录变短又回来。
// 排在它后面的合并、返工、评审结果都不许抢先，它报的那一轮正干着。
func TestNothingIsReleasedPastAHookNotYetHandled(t *testing.T) {
	words := map[string][]string{"rework": {"再改改"}}
	for _, op := range []string{"merge", "rework", "review"} {
		for _, why := range []string{"没读到位", "半份的题", "变短又回来"} {
			t.Run(op+"/"+why, func(t *testing.T) {
				open := t3Page
				if op == "review" {
					open = bnReview
				}
				j := open(t)
				gone := func() bool {
					return j.Gate.Done || len(j.Gate.Rework) > 0 || op == "review" && j.Gate.Wait != nil && j.Gate.Wait.Kind == "deliver"
				}
				if gone() {
					t.Fatal("没摆成")
				}
				q := mailDir() + "question.json"
				var old []byte
				if why == "变短又回来" {
					bnMB(j, 1)
					j.transcript(j.currentView())
					old, _ = os.ReadFile(j.Transcript)
					os.Truncate(j.Transcript, 0)
				} else if why == "没读到位" {
					bnMB(j, 100)
				} else {
					task.Put(q, []byte("{"), 0o600)
				}
				hook := bnHook(j)
				if op != "review" {
					bnPress(j, op, words[op]...)
				}
				for n := range 8 {
					if n == 2 {
						os.Remove(q)
					}
					if n == 1 && old != nil { // 原来那份回来了，还没到再试的时候
						task.Put(j.Transcript, old, 0o600)
						j.nextRetry = task.Now() + 60000
						j.input(task.Files("in"))
						j.tick()
					} else {
						v5Looks(j, 1)
					}
					_, e := os.Stat(hook)
					if gone() {
						t.Fatalf("第 %d 眼：t9 正干着，先放行了；钩子还在=%v：%s", n+1, e == nil, v5Show(j))
					}
					if j.Turn == "t9" {
						return
					}
				}
				t.Errorf("钩子一直没办：%s", v5Show(j))
			})
		}
	}
}
