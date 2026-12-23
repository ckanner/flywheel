package main

import (
	"os"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 第十七轮评审（AN01–AN08）里和信箱证据有关的几条。

// AN06 一件停没停妥只有一个判断，看自己和看别人用同一个：先看 state.json，它不在才看 run.json；
// 读不明就是查不清，说出是哪个文件，不当成还在干，也不当成停完。
func TestOneAnswerToWhetherATaskHasStopped(t *testing.T) {
	ended := `{"Exit":"` + proc.Stopped + `","Gen":"r1"}`
	for name, c := range map[string]struct {
		state, run string // 空是没有这个文件
		shut       string // 不让读的
		there      string
		says       string
	}{
		"现状说停妥了":          {`{"Stopped":true,"StopComplete":true}`, "", "", "停完", ""},
		"没有现状，运行登记说停妥了":   {"", ended, "", "停完", ""},
		"没有现状，运行登记没说停":    {"", `{"Gen":"r1"}`, "", "在", ""},
		"两份都没有":           {"", "", "", "在", ""},
		"现状说没停，运行登记是旧的":   {`{"Gate":{},"Stopped":false}`, ended, "", "在", ""},
		"没有现状，运行登记只有半份":   {"", `{"Exit":"sto`, "", "查不清", "run.json"},
		"没有现状，运行登记不让读":    {"", ended, "run.json", "查不清", "run.json"},
		"现状只有半份，运行登记说停妥了": {`{"Stopped":tr`, ended, "", "查不清", "state.json"},
		"现状不让读，运行登记说停妥了":  {`{"Stopped":true,"StopComplete":true}`, ended, "state.json", "查不清", "state.json"},
		"合并了没停":           {`{"Gate":{"Done":true}}`, "", "", "合并", ""},
	} {
		t.Run(name, func(t *testing.T) {
			first := mailScenery(t)
			dir := first + "/tasks/T9"
			mailPut(dir+"/mailbox.json", `"`+mailOther+`"`)
			mailPut(dir+"/host.json", `{"Instance":"`+mailOther+`","Task":"T9"}`)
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
		for state, me := range map[string]string{`{"Gate":{"Done":true}}`: "合并", `{"Gate":{"Done":true},"Stopped":true,"StopComplete":true}`: "停完", `{"Gate":{}}`: "在干"} {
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
