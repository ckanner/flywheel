package main

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 问题少写了一项：还没写完，或者写漏了。不能算办过，也不能摆出一道空题；同一个编号补全以后照样要问到你
// （第五轮评审 G-F27）。
func TestIncompleteQuestionKeepsItsID(t *testing.T) {
	const whole = `{"id":"q1","contract":1,"question":"留哪一份？"}`
	for what, first := range map[string]string{
		"只有编号": `{"id":"q1"}`, "缺约定号": `{"id":"q1","question":"留哪一份？"}`, "缺正文": `{"id":"q1","contract":1}`,
		"正文只有空白": `{"id":"q1","contract":1,"question":" \n"}`, "一次写全（对照）": whole,
	} {
		t.Run(what, func(t *testing.T) {
			j := s4Judge(t)
			j.record("step", facts{Code: j.snapshot().Code})
			if j.Session != "idle" {
				t.Fatalf("没摆成要验的样子：%s", j.Session)
			}
			path := mailDir() + "question.json"
			task.Put(path, []byte(first), 0o600)
			j.tick()
			if first != whole && j.Gate.Wait != nil {
				t.Errorf("头一眼：缺了东西，不该摆出这道题：%+v", j.Gate.Wait)
			}
			task.Put(path, []byte(whole), 0o600)
			j.tick()
			if w := j.Gate.Wait; w == nil || w.Kind != "question" || j.Question.Question != "留哪一份？" {
				t.Errorf("补全以后该问你“留哪一份？”，实际：题 %+v，正文 %q，提醒 %q", w, j.Question.Question, j.Warning)
			}
		})
	}
}

// 申诉也一样：少写一项，不能算办过、这一轮不能算没回执；补全以后要按补全的那一份去核对（第五轮评审 G-F27）。
func TestIncompleteDisputeKeepsItsID(t *testing.T) {
	const whole = `{"id":"d1","contract":1,"issue":"p","evidence":"见测试"}`
	for what, first := range map[string]string{
		"只有编号": `{"id":"d1"}`, "缺约定号": `{"id":"d1","issue":"p","evidence":"见测试"}`,
		"缺意见号": `{"id":"d1","contract":1,"evidence":"见测试"}`, "缺证据": `{"id":"d1","contract":1,"issue":"p"}`,
		"一次写全（对照）": whole,
	} {
		t.Run(what, func(t *testing.T) {
			j := s4Judge(t)
			v := j.snapshot()
			j.record("step", facts{Code: v.Code, Table: v.Table})
			j.Gate.Open = []string{"p"} // 评审留着一条意见 p
			path := mailDir() + "dispute.json"
			msg := func(op string) *task.Message {
				return &task.Message{Op: op, Launch: 1, SeatGen: s10Gen, Turn: "t1", PID: proc.Self().PID, Prompt: hook.Note(j.Gate.Letter)}
			}
			// 读了信，没交回执，写了申诉就停
			j.record("hook.start", facts{Code: v.Code, Table: v.Table, Message: msg("start")})
			task.Put(path, []byte(first), 0o600)
			stopped := false
			look := func() error { // 这一眼没看清，停下的消息还在收件夹里，下一眼再来
				return task.Try(func() {
					d := j.observe(v)
					if !stopped {
						d.Message = msg("stop")
						j.record("hook.stop", d)
						d.Message, stopped = nil, true
					}
					j.advance(d, v)
				})
			}
			err := look()
			if first != whole && (j.Stage == "verify" || j.Gate.Letter.Tries != 0) {
				t.Errorf("头一眼：阶段 %q，没回执记了 %d 次（%v）：缺了东西，不该去核对，也不该记", j.Stage, j.Gate.Letter.Tries, err)
			}
			task.Put(path, []byte(whole), 0o600)
			err = look()
			if j.Stage != "verify" || j.Dispute.ID != "d1" || j.Dispute.Issue != "p" || j.Dispute.Evidence != "见测试" {
				t.Errorf("补全以后该去核对这条申诉，实际：阶段 %q，申诉 %+v（%v）", j.Stage, j.Dispute, err)
			}
		})
	}
}

// 读过的对话记录在两眼之间换成了另一份，或者没了。新的开头写在旧位置之前，开始的钩子又没送到：
// 裁判要么认出正在忙，要么停下来说换了，不能照旧收下合并（第五轮评审 G-F08）。
func TestReplacedTranscriptDoesNotMerge(t *testing.T) {
	say := `{"type":"say","text":"` + strings.Repeat("a", 80) + `"}` + "\n"
	start := `{"type":"start","turn":"t2","prompt":""}` + "\n"
	same := strings.Replace(start, `""`, `"`+strings.Repeat("b", len(say)-len(start))+`"`, 1)
	for what, c := range map[string]struct {
		next  string
		merge bool
	}{
		"一样长": {same, false}, "更长、旧位置落在行尾": {same + `{"type":"say","text":"x"}` + "\n", false}, "没了": {"", false},
		"没换文件，截短了又长过头":       {"原地" + same + say, false},
		"没换文件，一样长，修改时间也改回去了": {"原地" + same, false}, "短了": {`{"type":"say"}` + "\n", false},
		"从来没有过（对照）":      {"没有过", true}, // 会话报了路径，客户端还没写：不算事
		"接着往后写了新的开头（对照）": {say + start, false}, "没动过（对照）": {say, true},
		// Codex 把放久了的记录压起来、续接时再解开：是另一份文件，读过的部分一字不差，不许因此停下来
		"换了一份、一字不差（对照）": {"换" + say, true}, "换了一份、前面不差、后面写了新的开头（对照）": {"换" + say + start, false},
	} {
		t.Run(what, func(t *testing.T) {
			j := s4Judge(t)
			code := j.snapshot().Code
			j.record("step", facts{Code: code})
			j.record("step", facts{Code: code, Receipt: j.Gate.Letter.ID})
			j.record("check.result", facts{Result: &result{Fails: []issue{}}})
			j.record("review.result", facts{Result: &result{Open: []issue{}}})
			j.record("step", facts{Code: code})
			s10Seat(j, proc.Self())
			j.Transcript = task.Dir + "chat"
			read := len(say)
			if c.next == "没有过" {
				read = 0
			} else {
				task.Put(j.Transcript, []byte(say), 0o600)
			}
			j.transcript(j.view)
			if j.Gate.Wait == nil || j.Gate.Wait.Kind != "deliver" || j.Chats[j.Transcript].Offset != int64(read) || j.Session != "idle" || len(same) != len(say) {
				t.Fatalf("没摆成要验的样子：%+v %+v %s", j.Gate.Wait, j.Chats, j.Session)
			}
			switch c.next {
			case say, "没有过":
			case "":
				task.Must(os.Remove(j.Transcript))
			default:
				if next, in := strings.CutPrefix(c.next, "原地"); in {
					was, err := os.Stat(j.Transcript)
					task.Must(err)
					task.Must(os.WriteFile(j.Transcript, []byte(next), 0o600)) // 同一个文件，截短再写
					task.Must(os.Chtimes(j.Transcript, was.ModTime(), was.ModTime()))
				} else {
					task.Put(j.Transcript, []byte(strings.TrimPrefix(c.next, "换")), 0o600) // 先写临时文件再改名：换了一份文件
				}
			}
			saveIn(task.Dir+"in/m.json", task.Message{Op: "merge", Args: []string{task.Num(j.Gate.Wait.ID)}})
			for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) { // 核完再办，也许不在头一眼
				j.nextRetry = 0
				j.input(task.Files("in"))
				if j.Gate.Done || !c.merge || time.Now().After(end) {
					break
				}
				j.tick()
			}
			if !c.merge { // 头几眼不收，后面几眼也不许收
				v5Looks(j, 4)
			}
			if strings.HasPrefix(c.next, "换") && (len(j.Held) != 0 || j.Problem != "") {
				t.Errorf("读过的部分一字不差，却停下来了：%v %q", j.Held, j.Problem)
			}
			if j.Gate.Done != c.merge {
				t.Errorf("合并收下了=%v，该是 %v：会话 %s，轮 %q，提醒 %q", j.Gate.Done, c.merge, j.Session, j.Turn, j.Warning)
			}
		})
	}
}
