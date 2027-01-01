package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 第十七轮评审（AN01–AN08）里和信箱证据有关的几条。

// AN06 一件停没停妥只有一个判断，看自己和看别人用同一个：先看 state.json，它不在才看 run.json；
// 读不明就是查不清，说出是哪个文件，不当成还在干，也不当成停完。
func TestOneAnswerToWhetherATaskHasStopped(t *testing.T) {
	// 父进程登记也照它自己写的样子写全
	run := func(exit string) string {
		return string(task.JSON(proc.RunRecord{Record: proc.Record{PID: 1, Born: 1}, Gen: "r1", JudgeGen: "j1", Since: 1, Exit: exit}))
	}
	ended := run(proc.Stopped)
	for name, c := range map[string]struct {
		state, run string // 空是没有这个文件
		shut       string // 不让读的
		there      string
		says       string
	}{
		"现状说停妥了":          {r5StateFile(r5Stopped), "", "", "停完", ""},
		"没有现状，运行登记说停妥了":   {"", ended, "", "停完", ""},
		"没有现状，运行登记没说停":    {"", run(""), "", "在", ""},
		"两份都没有":           {"", "", "", "在", ""},
		"现状说没停，运行登记是旧的":   {r5StateFile(r5Working), ended, "", "在", ""},
		"没有现状，运行登记只有半份":   {"", ended[:len(ended)/2], "", "查不清", "run.json"},
		"没有现状，运行登记不让读":    {"", ended, "run.json", "查不清", "run.json"},
		"现状只有半份，运行登记说停妥了": {r5StateFile(r5Stopped)[:40], ended, "", "查不清", "state.json"},
		"现状不让读，运行登记说停妥了":  {r5StateFile(r5Stopped), ended, "state.json", "查不清", "state.json"},
		"合并了没停":           {r5StateFile(r5Merged), "", "", "合并", ""},
	} {
		t.Run(name, func(t *testing.T) {
			first := mailScenery(t)
			dir := first + "/tasks/T9"
			r5MailTask(dir, mailOther, "/别处的树")
			for file, text := range map[string]string{"state.json": c.state, "run.json": c.run} {
				if text != "" {
					mailPut(dir+"/"+file, text)
				}
			}
			if c.shut != "" {
				mailShut(t, dir+"/"+c.shut)
			}
			mailSay(mailOther, dir)
			m := proc.InspectMail("resume", nil)
			if m.Box != "别号" || m.There != c.there {
				t.Errorf("那一件看成了 %q（%s），该是 %q：%s", m.There, m.Box, c.there, m.Issue)
			}
			if !strings.Contains(m.Issue, c.says) {
				t.Errorf("没说是哪个文件（%s）：%s", c.says, m.Issue)
			}
		})
	}
}

// AN03 原件看不清，来者自己走到了哪一步照样要看：已经合并的、停完的，下一步和没合并的不一样。
func TestEvidenceSaysWhereTheTaskItselfIs(t *testing.T) {
	unclear := map[string]func(t *testing.T, first string){
		"登记的原位置是坏链接": func(_ *testing.T, first string) {
			task.Must(os.MkdirAll(first+"/tasks", 0o700))
			task.Must(os.Symlink("/没有这里", first+"/tasks/T1"))
			mailSay(mailMine, first+"/tasks/T1")
		},
		"自己记的家看不清": func(_ *testing.T, _ string) { mailPut(mailHere()+"/host.json", `{"Home":"/半`) },
	}
	for what, set := range unclear {
		for state, me := range map[string]string{r5StateFile(r5Merged): "合并", r5StateFile(r5MergedOver): "停完", r5StateFile(r5Working): "在干"} {
			t.Run(what+"，"+me, func(t *testing.T) {
				first := mailScenery(t)
				set(t, first)
				mailPut(mailHere()+"/state.json", state)
				m := proc.InspectMail("release", nil)
				if m.Home != "查不清" && m.There != "链接" && m.There != "查不清" {
					t.Fatalf("没摆成：原件看得清：%+v", m.MailScene)
				}
				if m.Me != me {
					t.Errorf("来者是 %s，看成了 %s", me, m.Me)
				}
			})
		}
	}
}

// AN03 host.json 坏了，看不清的是自己这一份：话里写自己的目录，不写成信箱登记着的那一件。
func TestUnclearHostNamesItsOwnDirectory(t *testing.T) {
	for what, box := range map[string]string{"信箱登记给别人": `"` + mailOther + ` /别处/tasks/T9"`, "登记只有半份": `"1797`, "没有登记": ""} {
		t.Run(what, func(t *testing.T) {
			mailScenery(t)
			mailPut(mailHere()+"/host.json", `{"Home":"/半`)
			if box != "" {
				mailPut(mailDir()+"mailbox.json", box)
			}
			err := proc.CheckOriginal()
			if err == nil || !strings.Contains(err.Error(), mailHere()) || strings.Contains(err.Error(), "T9") {
				t.Errorf("看不清的是 %s 的 host.json，说的是：%v", mailHere(), err)
			}
		})
	}
}

// AN01 客户端进程还在，它在任务里的座位登记只有半份：认不出它，也确知有一个开着。出路是它退：
// 自己的信箱可以叫人关；说不出是谁的，只说等它退了以后。
func TestLiveClientWithBrokenSeatRecordHasAWayOut(t *testing.T) {
	for what, c := range map[string]struct {
		say  func()
		shut bool
	}{
		"信箱是自己的": {func() { mailSay(mailMine, mailHere()) }, true},
		"说不出是谁的": {func() { mailPut(mailDir()+"mailbox.json", `"1797`) }, false},
	} {
		t.Run(what, func(t *testing.T) {
			mailScenery(t)
			c.say()
			live := proc.Client{Record: proc.Self(), Home: task.Home, Launch: 1}
			live.SeatGen = "dev1"
			task.Save(mailDir()+"dev.json", live)
			mailPut(proc.SeatPath("dev", 1), `{"pid"`)
			m := proc.InspectMail("resume", nil)
			said := mailReason(m, m.Verdict())
			if m.Client != "查不清" {
				t.Errorf("座位登记读不明，还断定得了是 %q", m.Client)
			}
			if c.shut != strings.Contains(said, "关掉") || c.shut == strings.Contains(said, "退了以后") {
				t.Errorf("该叫关=%v，说的是：%s", c.shut, said)
			}
		})
	}
}

// AR20 自己的现状读不明时按放开：不知道停没停妥，就不能说“它没停、先去停”。说清是哪个文件、怎么办，信箱一动不动。
// 有登记说得出停妥了的（现状没有了，父进程登记写着），照停妥了放。
func TestReleaseWithOwnStateUnreadable(t *testing.T) {
	over := string(task.JSON(proc.RunRecord{Record: proc.Record{PID: 1, Born: 1}, Gen: "r1", JudgeGen: "j1", Since: 1, Exit: proc.Stopped}))
	for name, c := range map[string]struct {
		state, run string
		free       bool
	}{
		"停妥了，现状只有半份":     {r5StateFile(r5Stopped)[:40], over, false},
		"停妥了，现状是空对象":     {"{}", over, false},
		"没停，现状只有半份":      {r5StateFile(r5Working)[:40], "", false},
		"停妥了，现状没有了，登记还在": {"", over, true},
	} {
		t.Run(name, func(t *testing.T) {
			mailScenery(t)
			mailSay(mailMine, mailHere())
			for file, text := range map[string]string{"state.json": c.state, "run.json": c.run} {
				if text != "" {
					mailPut(mailHere()+"/"+file, text)
				}
			}
			v, said := releaseMail("release", time.Time{})
			_, err := os.Stat(mailDir() + "mailbox.json")
			if c.free != (v == "放") || c.free != os.IsNotExist(err) {
				t.Fatalf("该放开=%v，得到 %q，信箱登记 %v：%s", c.free, v, err, said)
			}
			if !c.free && (!strings.Contains(said, mailHere()+"/state.json") || !strings.Contains(said, "删掉") || !strings.Contains(said, task.Ctl("find", "T1", task.Home)) ||
				strings.Contains(said, "停止后") || strings.Contains(said, "fw ctl stop") || strings.Contains(said, "fw ctl resume")) {
				t.Errorf("没说清是哪个文件、怎么办，或者说成了没停：%s", said)
			}
		})
	}
}

// AN03 原件看不清时真敲一次放开：停妥了的，说已停止、看不清的是哪一处、先恢复、再放开；合并了还没停的，恢复以后先停。信箱一动不动。
// 信箱登记写明就是这个目录的，用不着看 host.json，坏了也照样放，所以坏的那两格登记也只有半份。
func TestReleaseSaysWhatToRestoreFirst(t *testing.T) {
	fw := t.TempDir() + "/fw"
	if out, err := exec.Command("go", "build", "-o", fw, ".").CombinedOutput(); err != nil {
		t.Fatalf("编不出来：%v %s", err, out)
	}
	host := func(string) string {
		mailPut(mailHere()+"/host.json", `{"Home":"/半`)
		mailPut(mailDir()+"mailbox.json", `"1797`)
		return mailHere() + "/host.json"
	}
	link := func(first string) string {
		task.Must(os.MkdirAll(first+"/tasks", 0o700))
		task.Must(os.Symlink("/没有这里", first+"/tasks/T1"))
		mailSay(mailMine, first+"/tasks/T1")
		return first + "/tasks/T1"
	}
	for name, c := range map[string]struct {
		state      func(*task.State)
		breaks     func(first string) string // 弄坏，答看不清的是哪一处
		says, then string
	}{
		"停妥了，登记的原位置是坏链接":            {r5Stopped, link, "已停止", "release"},
		"停妥了，登记和 host.json 都只剩半份":   {r5Stopped, host, "已停止", "release"},
		"合并了没停，登记的原位置是坏链接":          {r5Merged, link, "", "stop"},
		"合并了没停，登记和 host.json 都只剩半份": {r5Merged, host, "", "stop"},
	} {
		t.Run(name, func(t *testing.T) {
			first := mailScenery(t)
			mailPut(mailHere()+"/state.json", r5StateFile(c.state))
			where := c.breaks(first)
			box, err := os.ReadFile(mailDir() + "mailbox.json")
			task.Must(err)
			cmd := exec.Command(fw, "ctl", "release", "T1")
			cmd.Env = append(os.Environ(), "FW_HOME="+task.Home, "FW_HOST=none", "FW_TASK=", "FW_INSTANCE=")
			out, err := cmd.CombinedOutput()
			said := string(out)
			if err == nil || !strings.Contains(said, c.says) || !strings.Contains(said, where) || !strings.Contains(said, "恢复") || !strings.Contains(said, task.Ctl(c.then, "T1", task.Home)) {
				t.Errorf("该说 %q、%s、先恢复、再 %s，退出 %v：%s", c.says, where, c.then, err, said)
			}
			if now, _ := os.ReadFile(mailDir() + "mailbox.json"); string(now) != string(box) {
				t.Errorf("信箱动了：原来 %s，现在 %s", box, now)
			}
		})
	}
}
