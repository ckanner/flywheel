package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 原则七：读到哪、读的是不是同一份，要认得出（第五轮评审 G-F08、G-F11）。

// 读过的对话记录换了内容，或者没了：停下来，说得出是哪个文件。怎么都走得出去：
// 没到停下来原来那份就回来了，自己接着走；停了再回来，按了继续也不重读；换成的就是新的，按了继续从头读，新开头照样认出来在忙。
func TestReplacedTranscriptHasWayOut(t *testing.T) {
	old := `{"type":"start","turn":"t1","prompt":"你帮我看看"}` + "\n" + `{"type":"end","turn":"t1","how":"done"}` + "\n"
	next := `{"type":"start","turn":"t2","prompt":"` + strings.Repeat("新", len(old)) + `"}` + "\n" // 比读到的长
	for _, what := range []string{"换了内容", "没了"} {
		for _, out := range []string{"原来那份马上回来了", "停了以后原来那份回来了，按继续", "按继续"} {
			t.Run(what+"，"+out, func(t *testing.T) {
				j := s4Judge(t)
				j.record("step", facts{Code: j.snapshot().Code})
				s10Seat(j, proc.Self())
				j.Transcript = task.Dir + "chat"
				task.Put(j.Transcript, []byte(old), 0o600)
				j.tick()
				if j.Chats[j.Transcript].Offset != int64(len(old)) {
					t.Fatalf("没摆成要验的样子：%+v", j.Chats)
				}
				if what == "没了" {
					task.Must(os.Remove(j.Transcript))
				} else {
					task.Put(j.Transcript, []byte(next), 0o600)
				}
				if out == "原来那份马上回来了" {
					j.tick()
					if j.Problem == "" || j.Chats[j.Transcript].Offset != int64(len(old)) {
						t.Fatalf("没认出来：%q %+v", j.Problem, j.Chats)
					}
				}
				for range readLimit {
					if out != "原来那份马上回来了" {
						j.tick()
					}
				}
				if out != "原来那份马上回来了" && !j.Gate.Paused || !strings.Contains(j.Problem, j.Transcript) {
					t.Fatalf("没停下来说清楚是哪个文件：停着 %v，%q", j.Held, j.Problem)
				}
				if out != "按继续" {
					task.Put(j.Transcript, []byte(old), 0o600)
				}
				if out != "原来那份马上回来了" {
					saveIn(task.Dir+"in/r.json", task.Message{Op: "resume"})
					j.input(task.Files("in"))
				}
				for range 2 * readLimit {
					j.tick()
				}
				if j.Gate.Paused || slices.Contains(j.Held, "read") {
					t.Fatalf("还停着：%v %q", j.Held, j.Problem)
				}
				if out == "按继续" { // 没了的，这时候客户端又写出一份来
					task.Put(j.Transcript, []byte(next), 0o600)
					j.tick()
					if j.Turn != "t2" || j.Session != "busy" {
						t.Errorf("从头读，该认出第 t2 轮在忙：%s %q", j.Session, j.Turn)
					}
				} else if j.Session == "busy" || j.Chats[j.Transcript].Offset != int64(len(old)) {
					t.Errorf("还是原来那份，不该重读：%s %+v", j.Session, j.Chats)
				}
				s4Same(t, j)
			})
		}
	}
}

// 客户端写得到的每个文件，换成了命名管道：读它不许卡住，要说得出是哪个文件。
func TestPipeInPlaceOfAFileIsNotWaitedFor(t *testing.T) {
	chat := func(j *runner) string { return task.Dir + "chat" }
	mail := func(name string) func(*runner) string { return func(*runner) string { return task.Mail(name) } }
	for what, c := range map[string]struct {
		path func(j *runner) string
		read func(j *runner)
	}{
		"对话记录":       {chat, func(j *runner) { j.Transcript = chat(j); j.transcript(j.view) }},
		"对话记录有多长":    {chat, func(j *runner) { task.ChatSize(chat(j)); j.Transcript = chat(j); j.transcript(j.view) }},
		"问题":         {mail("question.json"), func(j *runner) { j.readRequest("question", map[string]bool{}) }},
		"申诉":         {mail("dispute.json"), func(j *runner) { j.readRequest("dispute", map[string]bool{}) }},
		"回执":         {mail("done/1.json"), func(*runner) { task.Receipt(1) }},
		"用例表":        {func(*runner) string { return task.Work("cases.json") }, func(j *runner) { j.snapshot() }},
		"信箱登记":       {mail("mailbox.json"), func(*runner) { proc.InspectMail("resume", nil) }},
		"座位登记":       {func(*runner) string { return hook.Path("dev", 1) }, func(*runner) { proc.ClientAt("dev", 1) }},
		"信":          {mail("inbox/1.md"), func(j *runner) { j.Mail = map[int]string{1: "信"}; task.Check(hook.Flush(j.State)) }},
		".gitignore": {func(*runner) string { return task.Work(".gitignore") }, func(j *runner) { j.bindMailbox() }},
	} {
		t.Run(what, func(t *testing.T) {
			j := s4Judge(t)
			s10Seat(j, proc.Self())
			path := c.path(j)
			task.Must(os.MkdirAll(path[:strings.LastIndex(path, "/")], 0o700))
			os.Remove(path)
			task.Must(unix.Mkfifo(path, 0o600))
			done := make(chan error, 1)
			go func() { done <- task.Try(func() { c.read(j) }) }()
			select {
			case err := <-done:
				if what == "信箱登记" { // 它不报错，结论里写着
					err = fmt.Errorf("%+v", proc.InspectMail("resume", nil))
				}
				if err == nil || !strings.Contains(err.Error(), path) {
					t.Errorf("没说是哪个文件：%v", err)
				}
			case <-time.After(5 * time.Second):
				t.Error("读管道，卡住了")
				for { // 放开它，别留着
					if f, err := os.OpenFile(path, os.O_WRONLY|unix.O_NONBLOCK, 0); err == nil {
						f.Close()
					}
					select {
					case <-done:
						return
					case <-time.After(20 * time.Millisecond):
					}
				}
			}
		})
	}
}

// 列名字、铺副本的命令快做完的那一刻，你按了暂停。more 是之后又起了几条 git。
func pauseAfterGit(t *testing.T, when, first string) (more func() int) {
	bin := t.TempDir()
	real, err := exec.LookPath("git")
	task.Must(err)
	saveIn(task.Dir+"p.json", task.Message{Op: "pause"})
	task.Must(os.MkdirAll(task.Dir+"in", 0o700))
	task.Put(bin+"/git", []byte(fmt.Sprintf("#!/bin/sh\ncase \" $* \" in *' %s '*) %s; mv '%sp.json' '%[3]sin/p.json'; exit 0;; esac\ntest -e '%[3]sin/p.json' && echo x >> '%s/more'\nexec '%s' \"$@\"\n", when, first, task.Dir, bin, real)), 0o700)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	return func() int { b, _ := os.ReadFile(bin + "/more"); return strings.Count(string(b), "x") }
}

// 仓库很大，光是一个个看文件就要好多秒（量过 32 万个，机器忙时 15 秒）。看到一半你按了暂停：放下这一眼去答你，不看完。
func TestHugeRepositoryStopsForYou(t *testing.T) {
	j := s4Judge(t)
	more := pauseAfterGit(t, "ls-files", `awk 'BEGIN{for(i=0;i<300000;i++)printf "H gone/%d%c",i,0}'`) // 都是登记过、现在不在了的
	if err := task.Try(func() { j.snapshot() }); err == nil || more() != 0 {
		t.Errorf("按了暂停，还是把三十万个都看完了，才停在后面的命令上：又起了 %d 条 git，%v", more(), err)
	}
}

// 给检查铺的副本很大，走一遍查链接的时候你按了暂停，同样要放下。
func TestHugeCopyStopsForYou(t *testing.T) {
	j := s4Judge(t)
	look, tree := j.snapshot(), t.TempDir()
	for i := range 8000 {
		task.Must(os.Symlink("x", fmt.Sprintf("%s/l%d", tree, i)))
	}
	pauseAfterGit(t, "checkout-index", "true")
	var err error
	if e := task.Try(func() { err = look.Freeze(tree) }); e == nil && err == nil {
		t.Error("按了暂停，还把八千个链接都查完了")
	}
}

// 读过的那一段很长，核它是不是还是同一份要分几眼：核完以前不放行，也不停下来；核完了一样就收下，不一样就停。
func TestLongTranscriptIsCheckedInPieces(t *testing.T) {
	const line, lines = 1 << 20, 200 // 200 MiB：一眼最多读 64 MiB，要四眼
	say := `{"type":"say","text":"` + strings.Repeat("a", line-25) + `"}` + "\n"
	for what, changed := range map[string]bool{"一字不差": false, "靠后的地方变了": true} {
		t.Run(what, func(t *testing.T) {
			j := t3Page(t)
			old, err := os.OpenFile(j.Transcript, os.O_APPEND|os.O_WRONLY, 0)
			task.Must(err)
			for range lines {
				_, err := old.WriteString(say)
				task.Must(err)
			}
			task.Must(old.Close())
			i, err := os.Stat(j.Transcript)
			task.Must(err)
			for range 50 {
				task.Try(func() { j.transcript(j.view) }) // 一眼读不完，它自己断开，下一眼接着
				if j.Chats[j.Transcript].Offset == i.Size() {
					break
				}
			}
			if j.Chats[j.Transcript].Offset != i.Size() || j.Session != "idle" {
				t.Fatalf("没摆成：读到 %d，一共 %d：%s", j.Chats[j.Transcript].Offset, i.Size(), v5Show(j))
			}
			next := task.Dir + "chat-next" // 换成另一份文件，像解开压过的记录那样
			task.Must(exec.Command("cp", j.Transcript, next).Run())
			if changed {
				f, err := os.OpenFile(next, os.O_WRONLY, 0)
				task.Must(err)
				_, err = f.WriteAt([]byte("b"), i.Size()-line/2)
				task.Must(errors.Join(err, f.Close()))
			}
			task.Must(os.Rename(next, j.Transcript))
			if t3Merge(j) || len(j.Held) != 0 || j.Problem != "" {
				t.Fatalf("一眼读不完 200 MiB，这就有了结论：%s", v5Show(j))
			}
			for range 40 { // 变了的连着几眼都是才停，每一回都要核完
				if v5Looks(j, 1); j.Gate.Done || len(j.Held) != 0 {
					break
				}
			}
			if j.Gate.Done == changed || (len(j.Held) != 0) != changed {
				t.Errorf("核完了，合并收下了=%v：%s", j.Gate.Done, v5Show(j))
			}
		})
	}
}
