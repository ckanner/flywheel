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
