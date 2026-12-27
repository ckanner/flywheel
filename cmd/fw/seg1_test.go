package main

import (
	"bytes"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 第四轮第 1 段：控制请求只判一次。收下、拒绝、交付页暂不可用，三种都落盘；
// 同一个请求号再来（写完答复、删原件之前断了线），只补原来的答复，不再判。
// 正文和去重按来源分开：检查和评审、问题和申诉各用各的键。

// ask 投一个控制请求（文件名就是请求号），让裁判收一遍，返回答复。
func ask(t *testing.T, j *runner, name string, m task.Message) string {
	t.Helper()
	saveIn(task.Dir+"in/"+name, m)
	j.input(task.Files("in"))
	var why string
	if !task.Read(task.Dir+"out/"+name, &why) {
		t.Fatalf("请求 %s 没有答复", name)
	}
	return why
}

func events(t *testing.T) int {
	t.Helper()
	return bytes.Count(task.Events(false), []byte("\n"))
}

// 被拒的请求也记住了：换了状态以后原件再来，照样是原来的拒绝，不重新判。
// 两个断点都试：答复已写、原件没删；决定已落盘、答复还没写。
func TestRefusedControlNotJudgedAgain(t *testing.T) {
	j := newJudge(t)
	j.record("restart", facts{})
	v3 := task.Message{Op: "contract", Args: []string{"3", "第三版"}}
	first := ask(t, j, "a.json", v3)
	if first == "" || j.Gate.Contract != 1 {
		t.Fatalf("没摆成要验的样子：第 3 版该被拒（现在是第 1 版），答复 %q，约定第 %d 版", first, j.Gate.Contract)
	}
	if why := ask(t, j, "b.json", task.Message{Op: "contract", Args: []string{"2", "第二版"}}); why != "" || j.Gate.Contract != 2 {
		t.Fatalf("没摆成要验的样子：第 2 版该收下，答复 %q，约定第 %d 版", why, j.Gate.Contract)
	}
	// 裁判重启，从事件重建。这时第 3 版本来是可以收的
	j = replay(false)
	n := events(t)
	for _, gap := range []string{"答复已写、原件没删", "决定已落盘、答复还没写"} {
		if gap == "决定已落盘、答复还没写" {
			task.Remove(task.Dir + "out/a.json")
		}
		if why := ask(t, j, "a.json", v3); why != first || j.Gate.Contract != 2 {
			t.Fatalf("%s：同一个请求又判了一次。原来拒了（%q），重收以后答复 %q，约定到了第 %d 版", gap, first, why, j.Gate.Contract)
		}
	}
	if got := events(t); got != n {
		t.Fatalf("重收同一个请求不该再记决定，事件从 %d 条变成 %d 条", n, got)
	}
}

// 交付页暂不可用时按的合并：当时拒了，交付页可用以后原件再来，仍然是拒；换一个新请求才重新判。
func TestUnavailablePageRefusalStays(t *testing.T) {
	j := newJudge(t)
	task.Must(exec.Command("git", "init", "-q", task.Config.Tree).Run())
	task.Put(task.Config.Tree+"/code", []byte("A"), 0600)
	t.Setenv("FW_HOST", "sim")
	t.Setenv("FW_REX", task.Home+"/simulator")
	t.Setenv("REX_SERVER", "fake-only")
	task.Put(os.Getenv("FW_REX"), []byte("#!/bin/sh\necho '{\"blocks\":[{\"block_id\":\"w\"},{\"block_id\":\"d\"}]}'\n"), 0700)
	j.h = host.FromEnv()
	j.h.Register()
	j.h.Session = "s"
	j.h.Blocks["dev"] = "d"
	j.h.Blocks["run"] = "w"
	a := j.snapshot()
	j.record("restart", facts{})
	j.record("step", facts{Code: a.Code})
	j.record("step", facts{Code: a.Code, Receipt: j.Gate.Letter.ID})
	j.record("check.result", facts{Result: &result{Fails: []issue{}}})
	j.record("review.result", facts{Result: &result{Open: []issue{}}})
	j.record("step", facts{Code: a.Code})
	if j.Gate.Wait == nil || j.Gate.Wait.Kind != "deliver" {
		t.Fatalf("没摆出交付页：%+v", j.Gate.Wait)
	}
	merge := task.Message{Op: "merge", Args: []string{task.Num(j.Gate.Wait.ID)}}
	j.Reopen = "dev" // 开发那一格正在重开：交付页暂不可用
	first := ask(t, j, "m.json", merge)
	if !strings.Contains(first, "暂不可用") || j.Gate.Done {
		t.Fatalf("没摆成要验的样子：该答交付页暂不可用，答复 %q，已交付 %v", first, j.Gate.Done)
	}
	j.Reopen = ""
	if why := ask(t, j, "m.json", merge); why != first || j.Gate.Done {
		t.Fatalf("交付页可用以后，原来按“暂不可用”拒掉的合并又判了一次：答复 %q，已交付 %v", why, j.Gate.Done)
	}
	if why := ask(t, j, "m2.json", merge); why != "" || !j.Gate.Done {
		t.Fatalf("没摆成要验的样子：交付页可用时新的合并请求该收下，答复 %q，已交付 %v", why, j.Gate.Done)
	}
}

// 重放只恢复当时的决定：事件里记着拒绝的，按重放时的状态本可以收，也不收。
func TestReplayKeepsRefusal(t *testing.T) {
	j := newJudge(t)
	j.record("restart", facts{})
	j.record("ctl.contract", facts{ID: "x.json", Refusal: "当时不收", Message: &task.Message{Op: "contract", Args: []string{"2", "第二版"}}})
	j = replay(false)
	if j.Gate.Contract != 1 || j.Decisions["x.json"] != "当时不收" {
		t.Fatalf("重放把当时拒了的请求又判了一次：约定第 %d 版，记下的决定 %q", j.Gate.Contract, j.Decisions["x.json"])
	}
}

// 已经办过的退场请求原件又来：只补答复，不能把接班的裁判也请走；后面的请求照常办。
func TestDuplicateRetireLeavesSuccessorWorking(t *testing.T) {
	j := newJudge(t)
	j.record("restart", facts{})
	j.status = &proc.Judge{Gen: "j1"}
	saveIn(task.Dir+"in/1.json", task.Message{Op: "retire", Sender: proc.Self(), JudgeGen: "j1"})
	j.input(task.Files("in"))
	if !j.retire {
		t.Fatal("没摆成要验的样子：第一次退场请求该让这一代退")
	}
	j = replay(false) // 接班的裁判
	j.status = &proc.Judge{Gen: "j2"}
	saveIn(task.Dir+"in/0.json", task.Message{Op: "retire", Sender: proc.Self(), JudgeGen: "j1"}) // 另一份，头一回到，点的却是上一代
	saveIn(task.Dir+"in/1.json", task.Message{Op: "retire", Sender: proc.Self(), JudgeGen: "j1"})
	saveIn(task.Dir+"in/2.json", task.Message{Op: "pause"})
	j.input(task.Files("in"))
	if j.retire || !j.Gate.Paused {
		t.Fatalf("旧的退场请求原件又来，接班的裁判也退了（retire=%v），后面的暂停没办（paused=%v）", j.retire, j.Gate.Paused)
	}
	var why string
	if !task.Read(task.Dir+"out/0.json", &why) || why == "" {
		t.Errorf("点错了人的退场请求，没有说不收：%q", why)
	}
	if replay(false).retire {
		t.Error("重放以后又把接班的请走了")
	}
}

// 已经办过的“继续”原件又来：不能顺手又去认领信箱。
// 两个断点都试：答复已写、原件没删；决定已落盘、答复还没写（第五轮评审 G-F26）。
func TestDuplicateResumeDoesNotClaimMailbox(t *testing.T) {
	j := newJudge(t)
	j.record("restart", facts{})
	box := mailDir() + "mailbox.json"
	task.Mk(mailDir())
	task.Save(box, "另一件事")
	j.bindMailbox()
	if j.Mailbox == "" {
		t.Fatal("没摆成要验的样子：信箱归另一件事，该领不到")
	}
	first := ask(t, j, "r.json", task.Message{Op: "resume"})
	if first == "" {
		t.Fatal("没摆成要验的样子：信箱归另一件事，继续该被拒")
	}
	task.Remove(box) // 另一件事放手了
	for _, gap := range []string{"答复已写、原件没删", "决定已落盘、答复还没写"} {
		if gap == "决定已落盘、答复还没写" {
			task.Remove(task.Dir + "out/r.json")
		}
		why := ask(t, j, "r.json", task.Message{Op: "resume"})
		if _, err := os.Stat(box); err == nil || why != first {
			t.Fatalf("%s：办过的“继续”原件又来，只该补原来的答复（%q）；实际答复 %q，信箱被认领了 %v", gap, first, why, err == nil)
		}
	}
}

// 问题和申诉用同一个编号：各办各的，问题用过这个号，申诉照样读得到。
func TestSameIDQuestionAndDispute(t *testing.T) {
	j := newJudge(t)
	j.record("restart", facts{})
	j.record("step", facts{Code: "c"})
	task.Mk(mailDir())
	task.Save(mailDir()+"question.json", task.Request{ID: "same", Question: "先问一句", Contract: 1})
	d := j.observe(task.Snapshot{Code: "c"})
	if d.Question == nil {
		t.Fatal("没摆成要验的样子：问题该读到")
	}
	j.record("step", d)
	if why := ask(t, j, "a.json", task.Message{Op: "answer", Args: []string{task.Num(j.Gate.Wait.ID), "好"}}); why != "" { // 摆着题的时候不读后写的，等你答完
		t.Fatalf("没摆成要验的样子：没收下答案：%s", why)
	}
	task.Save(mailDir()+"dispute.json", task.Request{ID: "same", Issue: "p", Contract: 1, Evidence: "见测试"})
	if d = j.observe(task.Snapshot{Code: "c"}); d.Dispute == nil {
		t.Fatal("问题用过编号 same，同号的申诉就被当成办过了：问题和申诉该各自去重")
	}
}

// 检查和评审同一个编号：申诉页上给的是评审的原话。
func TestDisputePageShowsReviewText(t *testing.T) {
	j := newJudge(t)
	j.Texts["check p"], j.Texts["review p"] = "检查原文", "评审原文"
	j.Gate.Wait = &gate.Wait{Kind: "dispute", ID: 7, Arg: "p"}
	j.Line = "有申诉"
	var out string
	j.display = func(page string) { out = page }
	j.draw()
	if !strings.Contains(out, "p 评审原文") {
		t.Fatalf("申诉页上该是评审的原话，看到的是：\n%s", out)
	}
}

// 信、回执、问题、申诉、登记放在哪儿。
func mailDir() string { return task.Config.Tree + "/.fw/mail/" }
