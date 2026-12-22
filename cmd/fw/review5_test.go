package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 第五轮评审复现的毛病，先提交测试、再改程序：前三个在提交时的程序上因为该有的原因不过；
// 最后一个补的是评审说没测到的一半，现在就该过。时序都由测试自己摆好，不靠睡。

// 检查和评审都过了 A，按合并。取版本时登记完索引、写树之前，代码被改成 B。看完以后总可以再改，这个空子关不掉，
// 所以交付认的是冻结的那一份：要么不收、说代码变了；要么收下的就是 A，现状里点名交付的是 A，
// 并且过后看得见工作目录又变了。不许一声不响地收下（第五轮评审 G-F22，原则一）。
func TestEditDuringFinalLookIsNotSilent(t *testing.T) {
	j := newJudge(t)
	j.h = &host.Host{Mode: "none"}
	task.Must(exec.Command("git", "init", "-q", task.Config.Tree).Run())
	path := task.Config.Tree + "/code"
	task.Put(path, []byte("A"), 0600)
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
	// 假的 git：每次写树之前先把代码改成 B，再交给真的 git
	git, err := exec.LookPath("git")
	task.Must(err)
	bin := t.TempDir()
	t.Setenv("REVIEW_PATH", path)
	task.Put(bin+"/git", []byte("#!/bin/sh\ncase \" $* \" in *' write-tree '*) printf B > \"$REVIEW_PATH\";; esac\nexec \""+git+"\" \"$@\"\n"), 0700)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	task.Save(task.Dir+"in/m.json", task.Message{Op: "merge", Args: []string{task.Num(j.Gate.Wait.ID)}})
	j.input(task.Files("in"))
	if b, err := os.ReadFile(path); err != nil || string(b) != "B" {
		t.Fatalf("没摆成要验的样子：合并时该改成 B，读到 %q（%v）", b, err)
	}
	var why string
	if !task.Read(task.Dir+"out/m.json", &why) {
		t.Fatal("合并没有答复")
	}
	if !j.Gate.Done {
		if why == "" {
			t.Fatal("没收下，也没说为什么")
		}
		return
	}
	for range 3 { // 收下以后再看几眼
		j.tick()
	}
	j.publish()
	b, err := os.ReadFile(task.Dir + "state.json")
	task.Must(err)
	var state struct{ Line, Warning, Problem string }
	task.Must(json.Unmarshal(b, &state))
	said := state.Line + "\n" + state.Warning + "\n" + state.Problem
	if !strings.Contains(said, a.Code[:7]) || !strings.Contains(said, "变") {
		t.Fatalf("收下的是 A（%s），工作目录已经是 B：现状里该点名交付的是哪一份、说清后来又变了，实际说的是 %q", a.Code[:7], said)
	}
}

// 评审退回 x 以后约定换成第 2 版，同一眼里看到第 1 版的旧问题和第 2 版对 x 的申诉：
// 旧问题丢掉，申诉照样先核对，不能跟着一起丢、先发信让开发去改 x。（第五轮评审 G-F35）
func TestAppealSurvivesDroppedQuestion(t *testing.T) {
	j := newJudge(t)
	j.record("restart", facts{})
	j.record("step", facts{Code: "a"})
	j.record("step", facts{Code: "a", Receipt: j.Gate.Letter.ID})
	j.record("check.result", facts{Result: &result{Fails: []issue{}}})
	j.record("review.result", facts{Result: &result{Open: []issue{{ID: "x", Text: "待改"}}}})
	if j.record("step", facts{Code: "a"}) != "return" {
		t.Fatal("没摆成要验的样子：评审有意见，该退回")
	}
	j.record("step", facts{Code: "a"})
	j.record("ctl.contract", facts{ID: "v2", Message: &task.Message{Op: "contract", Args: []string{"2", "新约定"}}})
	if j.Gate.Contract != 2 || len(j.Gate.Open) != 1 {
		t.Fatalf("没摆成要验的样子：该换到第 2 版、x 还开着，实际第 %d 版，开着 %v", j.Gate.Contract, j.Gate.Open)
	}
	task.Save(task.Config.Tree+"/.fw/question.json", task.Request{Contract: 1, ID: "q", Question: "旧题"})
	task.Save(task.Config.Tree+"/.fw/dispute.json", task.Request{Contract: 2, ID: "d", Issue: "x", Evidence: "新证据"})
	inbox := task.Config.Tree + "/.fw/inbox"
	letters, err := os.ReadDir(inbox)
	task.Must(err)
	t0 := task.Snapshot{Code: "a"}
	d := j.observe(t0)
	if d.Question == nil || d.Dispute == nil {
		t.Fatal("没摆成要验的样子：旧问题和新申诉该同一眼读到")
	}
	j.advance(d, t0)
	after, err := os.ReadDir(inbox)
	task.Must(err)
	if j.Stage != "verify" || len(after) != len(letters) {
		t.Fatalf("旧问题丢掉以后该先核对对 x 的申诉、不发新信；实际阶段 %q，信箱里的信从 %d 封变成 %d 封", j.Stage, len(letters), len(after))
	}
}

// 一份评审在 open 里交回两条编号都是 r、正文不同的意见：要么两条都送到开发的信里，
// 要么整份当作无效结果重跑。不能悄悄只剩一条。结果走真的评审任务和结果文件。（第五轮评审 G-F44）
func TestSameIDItemsInOneReviewNotSilentlyMerged(t *testing.T) {
	j := s4Judge(t)
	fw := filepath.Join(t.TempDir(), "fw")
	if out, err := exec.Command("go", "build", "-o", fw, ".").CombinedOutput(); err != nil {
		t.Fatalf("编不出 fw：%v\n%s", err, out)
	}
	task.Self = fw // 评审任务的组长由 fw 来当
	task.Save(task.Dir+"judge.json", proc.Judge{Record: proc.Self(), Gen: "j1"})
	first, second := "第一条不能丢", "第二条也要送"
	want := task.Home + "/review.json"
	task.Put(want, []byte(`{"Open":[{"ID":"r","Text":"`+first+`"},{"ID":"r","Text":"`+second+`"}]}`), 0600)
	task.Config.Review = []string{"/bin/sh", "-c", `cp "$0" "$FW_OUT/result.json"`, want}
	task.Put(task.Config.Tree+"/code", []byte("A"), 0600)
	v := j.snapshot()
	j.record("step", facts{Code: v.Code})
	j.record("step", facts{Code: v.Code, Receipt: j.Gate.Letter.ID})
	j.record("check.result", facts{Result: &result{Fails: []issue{}}})
	if j.Stage != "review" {
		t.Fatalf("没摆成要验的样子：检查过了该轮到评审，实际阶段 %q", j.Stage)
	}
	before := j.Gate.Letter.ID
	j.start(v)
	for end := time.Now().Add(20 * time.Second); !j.job.Done(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("评审任务一直没跑完")
		}
	}
	// 照轮询的做法收结果：读结果文件、记下、往下走
	d := j.completed()
	if tree := j.releaseJob(); tree != "" {
		removeTree(tree)
	}
	j.record("review.result", *d)
	j.advance(facts{Code: v.Code}, v)
	var got []string
	for n := before + 1; n <= j.Gate.Letter.ID; n++ {
		if b, err := os.ReadFile(task.Config.Tree + "/.fw/inbox/" + task.Num(n) + ".md"); err == nil {
			got = append(got, string(b))
		}
	}
	mail := strings.Join(got, "\n")
	both := strings.Contains(mail, first) && strings.Contains(mail, second)
	rerun := !strings.Contains(mail, first) && !strings.Contains(mail, second) && j.Failures == 1 && j.Stage == "review"
	if !both && !rerun {
		t.Fatalf("同一份评审里两条同号的意见，该两条都送到、或者整份当无效重跑；实际评审算失败 %d 次、阶段 %q，评审以后的信：\n%s", j.Failures, j.Stage, mail)
	}
}

// 开座位要先把这一代记进流水、再真的起进程。这里让起进程那一步失败：失败时流水里已经有这一代的 launch，
// 代号和登记的格子一致，就不会有“起了还没记”。（第五轮评审 G-F25）
func TestLaunchRecordedBeforeSeatStarts(t *testing.T) {
	j := s4Judge(t)
	task.Self = task.Home + "/missing" // 没有这个文件：起进程那一步出错，什么也没起来
	task.Config.Dev = task.Client{Door: "codex", Command: []string{"/usr/bin/true"}}
	task.Config.Segments = 1
	task.Save(task.Dir+"spec.json", task.Config)
	before := len(task.Events(false))
	var failed any
	func() {
		defer func() { failed = recover() }()
		j.replaceSeat("dev", 1, false, soon())
	}()
	if failed == nil {
		t.Fatal("没摆成要验的样子：起进程该失败")
	}
	gen := host.Load(false).Panes["dev"].Gen
	if gen == "" {
		t.Fatalf("没摆成要验的样子：开格该登记一代（%v）", failed)
	}
	var launches []string
	for line := range strings.Lines(string(task.Events(false)[before:])) {
		if strings.Contains(line, `"kind":"launch"`) {
			launches = append(launches, line)
		}
	}
	if len(launches) != 1 || !strings.Contains(launches[0], string(gen)) {
		t.Fatalf("起进程失败（%v）之前，流水里该已经记下这一代 %s 的 launch，实际：%v", failed, gen, launches)
	}
}
