package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 原则七：读到哪、读的是不是同一份，要认得出（第五轮评审 G-F08、G-F11）。

// r7Until 一眼一眼看，看到要等的为止。每两眼隔多久由程序定，这里只管最后等不等得到。
func r7Until(j *runner, done func() bool) bool {
	for end := time.Now().Add(20 * time.Second); !done(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			return false
		}
		j.nextRetry = 0
		j.tick()
	}
	return true
}

// 读过的对话记录换了内容、短了，或者没了：停下来，说得出是哪个文件、原来读到哪儿。怎么都走得出去：
// 没到停下来原来那份就回来了，自己接着走；停了再回来，按了继续也不重读；换成的就是新的，按了继续照换会话办：里面早写着的都是历史，
// 从那一刻的末尾接着读，没写结束的一轮不算在忙，早写着的坏行也不为它停。没了的不要了，以后再出现从头读。
// 原来那份里有一行坏的、你按过跳过：还是原来那份，不再为它停；换了的，跳过的决定作废，后来又写出一模一样的一行，照样要停。
func TestReplacedTranscriptHasWayOut(t *testing.T) {
	bad := "坏的一行\n"
	old := `{"type":"start","turn":"t1","prompt":"你帮我看看"}` + "\n" + `{"type":"end","turn":"t1","how":"done"}` + "\n" + bad
	next := `{"type":"say","text":"x"}` + "\n" + `{"type":"start","turn":"t2","prompt":"` + strings.Repeat("新", len(old)) + `"}` + "\n" + bad // 比读到的长
	read := func(j *runner) bool { return slices.Contains(j.Held, "read") }
	resume := func(j *runner) {
		saveIn(task.Dir+"in/"+task.Token()+".json", task.Message{Op: "resume"})
		j.nextRetry = 0
		j.input(task.Files("in"))
	}
	for _, what := range []string{"换了内容", "短了", "没了"} {
		for _, out := range []string{"原来那份马上回来了", "停了以后原来那份回来了，按继续", "按继续"} {
			t.Run(what+"，"+out, func(t *testing.T) {
				j := s4Judge(t)
				j.record("step", facts{Code: j.snapshot().Code})
				s10Seat(j, proc.Self())
				j.Transcript = task.Dir + "chat"
				task.Put(j.Transcript, []byte(old), 0o600)
				if !r7Until(j, func() bool { return read(j) }) {
					t.Fatal("没摆成要验的样子：坏的一行没停下来")
				}
				resume(j) // 看过了，跳过它
				if !r7Until(j, func() bool { return j.Chats[j.Transcript].Offset == int64(len(old)) }) || len(j.Held) != 0 {
					t.Fatalf("没摆成要验的样子：%v %+v", j.Held, j.Chats)
				}
				says := func() string { return j.Problem + "\n" + j.Warning }
				if r7Until(j, func() bool { return !strings.Contains(says(), j.Transcript) }); strings.Contains(says(), j.Transcript) {
					t.Fatalf("没摆成要验的样子：跳过了还在说它：%q", says())
				}
				switch what {
				case "没了":
					task.Must(os.Remove(j.Transcript))
				case "短了":
					task.Must(os.WriteFile(j.Transcript, []byte(`{"type":"start","turn":"t9","prompt":"早先的"}`+"\n"), 0o600)) // 里面有一轮没写结束
				default:
					task.Put(j.Transcript, []byte(next), 0o600)
				}
				if out == "原来那份马上回来了" {
					j.nextRetry = 0
					j.tick() // 头一眼只提醒：写成了要你处理的事（Problem），主循环就再也不看下一眼，原来那份回来也没人知道
					if j.Problem != "" || len(j.Held) != 0 || j.Gate.Paused {
						t.Fatalf("才看了一眼就停下来了：%s", v5Show(j))
					}
				} else {
					looks, early := -1, ""
					if !r7Until(j, func() bool {
						stopped := read(j) && j.Gate.Paused
						if looks++; !stopped && j.Problem != "" {
							early = j.Problem
						}
						return stopped
					}) {
						t.Fatalf("没停下来：停着 %v，%q", j.Held, says())
					}
					if looks < readLimit || early != "" {
						t.Errorf("要连着看三眼才下结论，这里看了 %d 眼就停了，没停之前已经写成要你处理的事：%q", looks, early)
					}
				}
				s := says()
				if place := strings.ReplaceAll(s, j.Transcript, ""); place == s || !strings.Contains(place, task.Num(len(old))) && !strings.Contains(place, "3 行") || j.Chats[j.Transcript].Offset != int64(len(old)) {
					t.Fatalf("没说清楚是哪个文件、原来读到哪儿（%d，第 3 行）：%q %+v", len(old), s, j.Chats)
				}
				if out != "按继续" {
					task.Put(j.Transcript, []byte(old), 0o600)
				}
				before := len(task.Events(false))
				if out != "原来那份马上回来了" {
					resume(j)
				}
				if log := string(task.Events(false)[before:]); out == "按继续" && !strings.Contains(log, "chat") {
					t.Errorf("放弃了原来那份，流水里没记一笔：%s", log)
				}
				if !r7Until(j, func() bool { return !strings.Contains(says(), j.Transcript) }) || j.Gate.Paused || read(j) {
					t.Fatalf("还停着：%v %q", j.Held, says())
				}
				if out == "按继续" {
					had := r7Size(j.Transcript) // 按继续那一刻的末尾；没了的是 0
					for range 2 * readLimit {
						j.nextRetry = 0
						j.tick()
					}
					if j.Session != "idle" || len(j.Held) != 0 || strings.Contains(says(), j.Transcript) || j.Chats[j.Transcript].Offset != had {
						t.Fatalf("早写着的都是历史，该从末尾 %d 接着读，不忙、不停：%s %q %v %q %+v", had, j.Session, j.Turn, j.Held, says(), j.Chats)
					}
					// 客户端接着写：开了一轮，再一行坏的。短了、没了的，坏的正好又是第三行，和当初跳过的那一行一字不差
					more := `{"type":"start","turn":"t3","prompt":"接着问"}`
					if what == "没了" {
						more = `{"type":"say","text":"x"}` + "\n" + more
					}
					v6Line(t, j.Transcript, more)
					if !r7Until(j, func() bool { return j.Turn == "t3" && j.Session == "busy" }) || len(j.Held) != 0 {
						t.Errorf("后来写的要读得到，该认出那一轮在忙：%s %q %v，%q", j.Session, j.Turn, j.Held, says())
					}
					v6Line(t, j.Transcript, strings.TrimSuffix(bad, "\n"))
					if !r7Until(j, func() bool { return read(j) }) {
						t.Error("先前跳过那一行的决定该作废，后来又写出坏行，却没停")
					}
				} else {
					for range 2 * readLimit {
						j.nextRetry = 0
						j.tick()
					}
					if j.Session == "busy" || j.Chats[j.Transcript].Offset != int64(len(old)) || len(j.Held) != 0 || strings.Contains(says(), j.Transcript) {
						t.Errorf("还是原来那份，不该重读，也不该再为跳过的那一行停：%s %v %q %+v", j.Session, j.Held, says(), j.Chats)
					}
				}
				s4Same(t, j)
			})
		}
	}
}

func r7Size(path string) int64 {
	i, err := os.Stat(path)
	if os.IsNotExist(err) {
		return 0
	}
	task.Must(err)
	return i.Size()
}

// 客户端写得到的每个文件，换成了命名管道、目录、设备：读它不许卡住，也不许当成空的、没有的，要说得出是哪个路径。
// 走裁判平常那条路：收件、看一眼、按继续；说在哪一句提醒里不管。
func TestPipeInPlaceOfAFileIsNotWaitedFor(t *testing.T) {
	mail := func(name string) func() string { return func() string { return task.Mail(name) } }
	work := func(name string) func() string { return func() string { return task.Work(name) } }
	chat := func() string { return task.Home + "/chat" } // 真的对话记录不在任务目录里
	for what, c := range map[string]struct {
		path func() string
		read func(j *runner) string // 不走裁判那条路的，单说
	}{
		"对话记录": {chat, nil},
		"对话记录有多长": {chat, func(j *runner) string { // 钩子、起座位的记长度，读不了不许当成 0
			n := int64(-1)
			err := task.Try(func() { n = task.ChatSize(j.Transcript) })
			return fmt.Sprint(n, err)
		}},
		"问题":         {mail("question.json"), nil},
		"申诉":         {mail("dispute.json"), nil},
		"回执":         {mail("done/1.json"), nil},
		"用例表":        {work("cases.json"), nil},
		"信":          {mail("inbox/1.md"), nil},
		"信箱登记":       {mail("mailbox.json"), nil},
		"开发登记":       {mail("dev.json"), nil},
		"商量登记":       {mail("plan.json"), nil},
		"座位登记":       {func() string { return proc.SeatPath("dev", 1) }, nil},
		".gitignore": {work(".gitignore"), nil},
	} {
		for _, thing := range []string{"管道", "目录", "设备"} {
			t.Run(what+"，"+thing, func(t *testing.T) {
				j := s4Judge(t)
				s10Seat(j, proc.Self())
				j.Transcript = chat()
				task.Put(j.Transcript, []byte(`{"type":"say"}`+"\n"), 0o600)
				j.tick()
				if j.Gate.Letter == nil || j.Gate.Letter.ID != 1 || j.Problem != "" || len(j.Held) != 0 {
					t.Fatalf("没摆成要验的样子：%s", v5Show(j))
				}
				path := c.path()
				task.Must(os.MkdirAll(path[:strings.LastIndex(path, "/")], 0o700))
				os.Remove(path)
				switch thing {
				case "管道":
					task.Must(unix.Mkfifo(path, 0o600))
				case "目录":
					task.Must(os.Mkdir(path, 0o700))
				case "设备":
					task.Must(os.Symlink("/dev/null", path))
				}
				look := func() string {
					if c.read != nil {
						return c.read(j)
					}
					j.nextRetry = 0
					err := task.Try(func() { j.bindMailbox(); j.input(task.Files("in")); j.tick() })
					return fmt.Sprint(err, "\n", j.Problem, "\n", j.Warning, "\n", j.Mailbox)
				}
				if c.read == nil {
					saveIn(task.Dir+"in/r.json", task.Message{Op: "resume"})
				}
				done := make(chan bool, 1)
				var said string
				go func() {
					for range 4 {
						if said = look(); strings.Contains(said, path) {
							break
						}
						time.Sleep(300 * time.Millisecond)
					}
					done <- true
				}()
				stuck := false
				for start := time.Now(); ; {
					select {
					case <-done:
						if !stuck && !strings.Contains(said, path) {
							t.Errorf("没说是哪个路径：%s", said)
						}
						return
					case <-time.After(20 * time.Millisecond):
					}
					// 机器再忙也不冤枉：打得开写的一头，才是真有人等在读的一头。打开过一次，它也就放开了。
					if thing == "管道" && (stuck || time.Since(start) > 3*time.Second) {
						if f, err := os.OpenFile(path, os.O_WRONLY|unix.O_NONBLOCK, 0); err == nil {
							f.Close()
							if !stuck {
								t.Error("读管道，卡住了")
							}
							stuck = true
						}
					}
					if time.Since(start) > 2*time.Minute {
						t.Fatal("两分钟还没看完这几眼")
					}
				}
			})
		}
	}
}

// 列名字、铺副本的命令做完的那一刻，你按了暂停。more 是之后又起了几条 git。
func pauseAfterGit(t *testing.T, when string) (more func() int) {
	bin := t.TempDir()
	real, err := exec.LookPath("git")
	task.Must(err)
	saveIn(task.Dir+"p.json", task.Message{Op: "pause"})
	task.Must(os.MkdirAll(task.Dir+"in", 0o700))
	task.Put(bin+"/git", []byte(fmt.Sprintf(`#!/bin/sh
test -e '%[1]sin/p.json' && echo x >> '%[2]s/more'
case " $* " in *' %[4]s '*) '%[3]s' "$@"; got=$?; mv '%[1]sp.json' '%[1]sin/p.json'; exit $got;; esac
exec '%[3]s' "$@"
`, task.Dir, bin, real, when)), 0o700)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	return func() int { b, _ := os.ReadFile(bin + "/more"); return strings.Count(string(b), "x") }
}

// 仓库很大，光是一个个看文件就要好多秒（量过 32 万个，机器忙时 15 秒）。看到一半你按了暂停：放下这一眼去答你，不看完。
// 排在最后的那一个看不了：说得出它，就是看完了。
func TestHugeRepositoryStopsForYou(t *testing.T) {
	j := s4Judge(t)
	var index strings.Builder
	for i := range 300000 { // 都是登记过、现在不在了的
		fmt.Fprintf(&index, "100644 %040x\tgone/%d\n", 1, i)
	}
	fmt.Fprintf(&index, "100644 %040x\tzzz/last\n", 1)
	add := exec.Command("git", "-C", task.Config.Tree, "update-index", "--index-info")
	add.Stdin = strings.NewReader(index.String())
	task.Must(add.Run())
	task.Must(os.Mkdir(task.Config.Tree+"/zzz", 0))
	t.Cleanup(func() { os.Chmod(task.Config.Tree+"/zzz", 0o700) })
	more := pauseAfterGit(t, "ls-files")
	var code string
	err := task.Try(func() { code = j.snapshot().Code })
	if len(task.Files("in")) != 1 {
		t.Fatalf("没摆成要验的样子：没轮到按暂停（%v，%s）", err, j.warnings())
	}
	if says := fmt.Sprint(err, j.warnings()); code != "" || more() != 0 || strings.Contains(says, "zzz") {
		t.Errorf("按了暂停，还是把三十万个都看完了：版本 %q，又起了 %d 条 git，%s", code, more(), says)
	}
}

// 给检查铺的副本很大，走一遍查链接的时候你按了暂停，同样要放下。排在最后的那个链接指到外面：说得出它，就是走完了。
func TestHugeCopyStopsForYou(t *testing.T) {
	j := s4Judge(t)
	look, tree := j.snapshot(), t.TempDir()
	var making sync.WaitGroup
	for d := range 20 { // 两万个，分开摆得快些
		making.Go(func() {
			dir := fmt.Sprintf("%s/d%d", tree, d)
			task.Must(os.Mkdir(dir, 0o700))
			for i := range 1000 {
				task.Must(os.Symlink("x", fmt.Sprintf("%s/l%d", dir, i)))
			}
		})
	}
	making.Wait()
	task.Must(os.Symlink("/outside", tree+"/zzz"))
	pauseAfterGit(t, "checkout-index")
	var err error
	if e := task.Try(func() { err = look.Freeze(tree) }); e != nil {
		err = e
	}
	if len(task.Files("in")) != 1 {
		t.Fatalf("没摆成要验的样子：没轮到按暂停（%v）", err)
	}
	if err == nil || strings.Contains(err.Error(), "zzz") {
		t.Errorf("按了暂停，还把两万个链接都查完了：%v", err)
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
			more, err := os.OpenFile(j.Transcript, os.O_APPEND|os.O_WRONLY, 0) // 平常只是变长的，用不着重核：一眼就读到末尾
			task.Must(err)
			_, err = more.WriteString(`{"type":"say"}` + "\n")
			task.Must(errors.Join(err, more.Close()))
			i, err = os.Stat(j.Transcript)
			task.Must(err)
			if task.Try(func() { j.transcript(j.view) }); j.Chats[j.Transcript].Offset != i.Size() {
				t.Errorf("只是往后多了一行，一眼没读到末尾：读到 %d，一共 %d", j.Chats[j.Transcript].Offset, i.Size())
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
			for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(20 * time.Millisecond) { // 变了的连着几眼都是才停，每一回都要核完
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

// 旧流水里的位置没带摘要：照现在的内容补上，不停，照样能合并；补上以后再换了内容，就认得出（前一半今天就过，防退步）。
func TestOldPositionWithoutDigestIsAccepted(t *testing.T) {
	for _, changed := range []bool{false, true} {
		t.Run(fmt.Sprintf("后来换了=%v", changed), func(t *testing.T) {
			j := t3Page(t)
			c := j.Chats[j.Transcript]
			j.Chats[j.Transcript] = task.Cursor{Path: c.Path, Gen: c.Gen, Offset: c.Offset, Line: c.Line}
			v5Looks(j, 4)
			if len(j.Held) != 0 || strings.Contains(j.Problem+j.Warning, j.Transcript) || j.Chats[j.Transcript].Offset != c.Offset {
				t.Fatalf("只是没有摘要，却停下来了：%s", v5Show(j))
			}
			if changed {
				task.Put(j.Transcript, []byte(`{"type":"bye"}`+"\n"), 0o600) // 一样长：短了、长了不用摘要也看得出
				if c.Offset != int64(len(`{"type":"bye"}`+"\n")) {
					t.Fatalf("没摆成：换上的不是一样长：%d", c.Offset)
				}
			}
			for end := time.Now().Add(10 * time.Second); !t3Merge(j) && !changed && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
				v5Looks(j, 1)
			}
			if j.Gate.Done == changed {
				t.Errorf("合并收下了=%v：%s", j.Gate.Done, v5Show(j))
			}
		})
	}
}
