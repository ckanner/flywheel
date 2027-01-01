package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/ckanner/flywheel/internal/atlas"
	"github.com/ckanner/flywheel/internal/flow"
	"github.com/ckanner/flywheel/internal/lesson"
	"github.com/ckanner/flywheel/internal/task"
)

// Check the real seat, job registration, stage command and replay across
// process boundaries. Only the official client processes are substituted.
func TestApprovedFolder(t *testing.T)           { approvedLoop(t, "folder") }
func TestApprovedNeon(t *testing.T)             { approvedLoop(t, "neon") }
func TestApprovedMovedBeforeApply(t *testing.T) { approvedLoop(t, "moved") }
func TestApprovedNativeLoop(t *testing.T)       { approvedLoop(t, "direct") }
func TestApprovedIntegration(t *testing.T)      { approvedLoop(t, "integrate") }
func TestApprovedTurnBudget(t *testing.T)       { approvedLoop(t, "budget") }
func TestApprovedHungClient(t *testing.T)       { approvedLoop(t, "hung") }
func TestApprovedSwitchReviewer(t *testing.T)   { approvedLoop(t, "switch") }
func TestApprovedLoginRecovery(t *testing.T) {
	for _, mode := range []string{"login", "empty-output"} {
		t.Run(mode, func(t *testing.T) { approvedLoop(t, mode) })
	}
}
func TestApprovedEscalation(t *testing.T)       { approvedLoop(t, "escalate") }
func TestApprovedPublication(t *testing.T)      { approvedLoop(t, "push") }
func TestApprovedReconfirmation(t *testing.T)   { approvedLoop(t, "again") }
func TestApprovedLostMergeReceipt(t *testing.T) { approvedLoop(t, "restart") }

// Check each completed round, even if the next one has already started.
// The usual poll deadline applies separately to each required outcome.
func (l *lab) awaitReturn(round int, want string) {
	l.Helper()
	dir := l.home + "/tasks/" + l.task + "/"
	l.poll(want, func() bool {
		var v task.State
		err := task.ReadJSON(dir+"state.json", &v)
		if os.IsNotExist(err) {
			return false
		}
		l.ok(err)
		if v.Usage == nil || len(v.Usage.History) < round {
			return false
		}
		r := v.Usage.History[round-1]
		if r.Outcome == "" {
			return false
		}
		if r.Number != round || r.Outcome != want {
			l.fail("第 %d 轮应为%s，实际 %+v", round, want, r)
		}
		return true
	})
}

func approvedLoop(t *testing.T, mode string) {
	l := newLab(t, "claude", host())
	script, err := os.ReadFile("testdata/approval_client.py")
	l.ok(err)
	exe := l.dir + "/client-fixture"
	l.ok(os.WriteFile(exe, script, 0700))
	root := l.tree
	git := func(args ...string) string {
		c := exec.Command("/usr/bin/git", append([]string{"-c", "core.hooksPath=/dev/null", "-c", "user.name=t", "-c", "user.email=t@example.org", "-c", "commit.gpgSign=false"}, args...)...)
		c.Dir = root
		b, e := c.CombinedOutput()
		if e != nil {
			t.Fatalf("%v %s %v", args, b, e)
		}
		return strings.TrimSpace(string(b))
	}
	l.write(l.tree+"/test_word.py", "import unittest, pathlib\nclass Words(unittest.TestCase):\n def test_word(self): self.assertIn(pathlib.Path('code.txt').read_text(), ['partial','correct'])\n")
	git("add", "test_word.py")
	git("commit", "-qm", "red")
	bare := l.dir + "/bare.git"
	if mode == "push" {
		git("init", "--bare", "-q", bare)
		git("remote", "add", "origin", bare)
	}
	const command = "/usr/bin/python3 -B -m unittest discover -v"
	const page = `# Word
原话：显示正确的词
交：代码
大小：小
样子：不用 不含界面
碰到：code.txt test_word.py
## 要做
- R1 存入正确的单词
## 验收
- A1 [检查，现在不过] ` + command + ` （R1）
  - A1.1 单词合法
- A2 [评审] 单词完整 （R1）
`
	l.write(l.home+"/config.toml", fmt.Sprintf("[clients.claude]\nprogram = %q\n[clients.codex]\nprogram = %q\n", exe, exe))
	l.write(l.dir+"/project.toml", "[git]\nfrom='main'\ninto='main'\n[check.all]\nrun='"+command+"'\n[paths]\ntests=['test_*.py']\n")
	if mode == "budget" {
		l.write(l.home+"/config.toml", "[limits]\ncalls=3\n"+read(l.home+"/config.toml"))
		l.write(l.home+"/repeat-question", "")
	}
	if mode == "hung" {
		l.write(l.home+"/config.toml", fmt.Sprintf("[limits]\nstall_seconds=3\n[clients.claude]\nprogram = %q\n[clients.codex]\nprogram = %q\n", exe, exe))
		l.write(l.home+"/hang", "")
	}
	raw := page
	writer := "claude"
	if mode == "neon" {
		writer = "agy"
		raw = strings.Replace(raw, "大小：小", "大小：小\n开发：日常", 1)
		l.write(l.home+"/config.toml", fmt.Sprintf("[clients.agy]\nprogram = %q\n[clients.codex]\nprogram = %q\n", exe, exe))
	}
	if mode == "again" {
		raw += "- A3 [你看] 核对单词与上游组合 （R1）\n"
	}
	l.write(l.dir+"/task.md", raw)
	invoke := func(ok bool, args ...string) []byte {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), l.fw, args...)
		cmd.Dir = l.tree
		cmd.Env = append(l.env(), "HOME="+l.dir+"/user")
		b, e := cmd.CombinedOutput()
		if ok != (e == nil) {
			t.Fatalf("%v: %v %s", args, e, b)
		}
		return b
	}
	kind, projectDir := "--repo", "."
	if mode == "folder" {
		root = l.dir + "/plain"
		l.ok(os.Mkdir(root, 0700))
		for _, name := range []string{"code.txt", "test_word.py"} {
			l.write(root+"/"+name, read(l.tree+"/"+name))
		}
		kind, projectDir = "--folder", root
	}
	prep := invoke(true, "prepare", l.task, kind, projectDir, "--page", l.dir+"/task.md", "--project", l.dir+"/project.toml", "--developer", writer)
	var v0 flow.Proposal
	l.ok(json.Unmarshal(prep, &v0))
	o := v0.Order
	if (mode != "folder" && o.Root != l.tree) || (mode == "folder" && (o.Root == root || o.Folder == nil || o.Folder.Dir != root)) || o.Before.Observed["A1"].OK || len(o.Before.Questions) != 0 || o.Reviewer.Door != "codex" || v0.Revision != o.Digest() {
		t.Fatal("wrong order")
	}
	if b := invoke(false, "approve", l.task, "--revision", strings.Repeat("0", 64)); !strings.Contains(string(b), "送审版本") {
		t.Fatalf("stale: %s", b)
	}
	if mode == "switch" {
		l.write(l.home+"/switch-reader", "")
		l.write(l.home+"/config.toml", fmt.Sprintf("[clients.claude]\nprogram = %q\n[clients.codex]\nprogram = %q\n[clients.agy]\nprogram = %q\n", exe, exe, exe))
	}
	if mode == "empty-output" {
		mode = "login"
		l.write(l.home+"/early-exit", "")
	}
	if mode == "login" {
		l.write(l.home+"/drop-review", "")
	}
	if mode == "escalate" {
		l.write(l.home+"/escalate", "")
	}
	invoke(true, "approve", l.task, "--revision", v0.Revision)
	clone := o.Tree
	l.tree = clone
	if mode == "budget" {
		checkTurnBudget(l)
		return
	}
	if mode == "hung" {
		pending := func(s status) bool {
			return slices.Contains(s.Held, "provider") && strings.Contains(s.Line, "没有新输出") && s.NeedsYou
		}
		l.until("第二次卡死才等人", pending)
		var blocked task.State
		l.ok(task.ReadJSON(l.home+"/tasks/"+l.task+"/state.json", &blocked))
		rows := strings.Fields(read(l.home + "/hung-turns"))
		if len(rows) != 6 || rows[0] != rows[3] || rows[1] == rows[4] || rows[2] != "False" || rows[5] != "True" || blocked.Service == nil || blocked.Service.Kind != task.Stalled || blocked.Service.Count != 2 || blocked.Gate.Launch != 1 {
			l.fail("卡死重开不符 %v %+v", rows, blocked.Service)
		}
		l.killJudge()
		l.until("裁判重启后仍等人", pending)
		if len(strings.Fields(read(l.home+"/hung-turns"))) != 6 {
			t.Fatal("擅自重开")
		}
		return
	}
	if mode == "escalate" {
		s := l.until("同一家升档一次后等人", func(s status) bool { return s.wait() == "stuck" || len(s.Held) > 0 })
		if s.wait() != "stuck" || s.Gate.Wait.Arg != "noprogress" || s.Gate.Launch != 2 {
			l.fail("升级不符 %+v", s)
		}
		var got task.State
		l.ok(task.ReadJSON(l.home+"/tasks/"+l.task+"/state.json", &got))
		if got.HigherLaunch != 2 || got.Session != "idle" || got.Delivered != "" || read(root+"/code.txt") != "开工" {
			l.fail("卡住时不应该继续")
		}
		l.killJudge()
		l.until("重启后仍等人", func(v status) bool {
			return v.wait() == "stuck" && v.Gate.Wait.ID == s.Gate.Wait.ID && v.Gate.Launch == 2
		})
		l.settled()
		return
	}
	l.awaitReturn(1, "检查退回")
	calls := 2
	if mode == "switch" {
		calls++
		l.until("换家前登录失败", func(s status) bool { return s.NeedsYou && slices.Contains(s.Held, "provider") })
		l.poll("确认登录中断", func() bool {
			b, _ := os.ReadFile(l.home + "/queried")
			return string(b) == "out"
		})
		var a struct{ Summary, Key string }
		l.ok(json.Unmarshal(invoke(true, "offer", l.task), &a))
		if !strings.Contains(a.Summary, "agy") || len(a.Key) != 64 {
			l.fail("没有独立评审 %+v", a)
		}
		l.refused("switch", "stale")
		l.do("switch", a.Key)
		l.killJudge()
		l.refused("switch", a.Key)
	}
	if mode == "login" {
		calls++
		pending := func(s status) bool { return slices.Contains(s.Held, "provider") }
		l.until("评审登录已过期", pending)
		var blocked task.State
		l.ok(task.ReadJSON(l.home+"/tasks/"+l.task+"/state.json", &blocked))
		if blocked.Service == nil || blocked.Service.Kind != task.Auth || blocked.Service.Stage != "review" || blocked.Gate.Upgraded || blocked.Rounds != 2 {
			l.fail("错误的暂停 %+v", blocked.Service)
		}
		l.killJudge()
		l.until("重启仍在等登录", pending)
		if _, err := os.Stat(l.home + "/early-exit"); err == nil {
			if read(l.home+"/queried") != "out" {
				t.Fatal("没有先核对登录")
			}
			l.ok(os.Remove(l.home + "/queried"))
		}
		if code, out := l.ctl("resume"); code != 0 {
			l.fail("查询失败 %s", out)
		}
		l.until("未登录不能继续", func(s status) bool { v, _ := os.ReadFile(l.home + "/queried"); return pending(s) && string(v) == "out" })
		l.ok(os.Rename(l.home+"/signed-out", l.home+"/authenticated"))
		if code, out := l.ctl("resume"); code != 0 {
			l.fail("查询失败 %s", out)
		}
		l.until("登录后从评审接着做", func(s status) bool { return !pending(s) })
		if read(l.home+"/queried") != "ok" {
			t.Fatal("未核实登录")
		}
	}
	l.awaitReturn(2, "评审退回")
	s := l.until("修复后待交付", func(s status) bool { return s.wait() == "deliver" || len(s.Held) > 0 })
	if s.wait() != "deliver" || len(s.Held) > 0 {
		l.fail("未到交付页 %+v", s)
	}
	if read(clone+"/code.txt") != "correct" || read(root+"/code.txt") != "开工" {
		t.Fatal("wrong tree")
	}
	var v task.State
	dir := l.home + "/tasks/" + l.task + "/"
	l.ok(task.ReadJSON(dir+"state.json", &v))
	if mode == "neon" && (o.Developer.Agent == nil || o.Developer.Agent.Check(clone) != nil || git("ls-tree", s.Gate.Wait.Key.Code, "--", task.AgentPath) != "") {
		t.Fatal("installed hooks leaked into the deliverable")
	}
	if mode == "switch" && (v.CurrentBuild == nil || v.CurrentBuild.Team == nil || v.CurrentBuild.Team.Code.Reviewer.Door != "agy" || read(l.dir+"/gemini") != "F1") {
		l.fail("新评审未继承未解决意见")
	}
	if v.Rounds != 3 {
		t.Fatalf("expected 3 submissions, got %d", v.Rounds)
	}
	if u := v.Usage; u == nil || u.Turns != 3 || u.Reviews != 2 || u.Calls != calls || u.FirstReview != "退回" || len(u.History) != 3 || u.History[2].Outcome != "通过" {
		t.Fatalf("observed turns and checks: %+v", u)
	}
	stale := exec.CommandContext(t.Context(), l.fw, "ctl", "pause", l.task)
	stale.Env = append(l.env(), "_FW_PANEL_VERSION=old")
	if b, e := stale.CombinedOutput(); e == nil || !strings.Contains(string(b), "这一版已经变了") {
		t.Fatalf("stale panel: %s %v", b, e)
	}
	if host() == "rex" {
		b := l.pane("run")
		if b == nil {
			l.fail("未找到面板")
		}
		waitFor := func(state, kind string) {
			l.poll("面板状态 "+state+" "+kind, func() bool {
				var data struct {
					Records []struct{ State, Kind, App string }
				}
				if json.Unmarshal(l.rex("block", "call", "-b", b.ID, "program_status"), &data) != nil {
					return false
				}
				return len(data.Records) == 1 && data.Records[0].App == "fw" && data.Records[0].State == state && data.Records[0].Kind == kind
			})
		}
		waitFor("blocked", "permission")
		l.rex("send", "-b", b.ID, "x")
		l.poll("等待确认停止", func() bool { return strings.Contains(string(l.rex("capture", "-b", b.ID, "--trim")), "回车确认") })
		l.rex("send", "-b", b.ID, "q")
		l.poll("取消停止", func() bool { return strings.Contains(string(l.rex("capture", "-b", b.ID, "--trim")), "已取消") })
		if code, out := l.ctl("pause"); code != 0 {
			l.fail("pause: %d %s", code, out)
		}
		waitFor("blocked", "question")
		l.rex("send", "-b", b.ID, "p")
		waitFor("blocked", "permission")
		l.until("已继续且交付页有效", func(v status) bool {
			return len(v.Held) == 0 && v.wait() == "deliver" && v.Gate.Wait.ID == s.Gate.Wait.ID
		})
		if mode == "direct" {
			l.exerciseMenu(invoke, s.Gate.Wait.ID)
			waitFor("blocked", "permission")
			// Rex keeps processes alive for Undo. While the panel is
			// absent the palette has to offer recovery, not a pause toggle.
			undo := l.closePane("run")
			l.until("面板已关，进程还在", func(v status) bool { return slices.Contains(v.Held, "run") })
			var rows []struct {
				ID, Badge, Version string
				Actions            []struct{ Key, Title string }
			}
			l.ok(json.Unmarshal(invoke(true, "rex", "list", "waiting"), &rows))
			if len(rows) != 1 || rows[0].ID != l.task || rows[0].Badge != "面板已关闭" || len(rows[0].Actions) != 1 || rows[0].Actions[0].Title != "找回面板" {
				t.Fatalf("closed panel in palette: %+v", rows)
			}
			undo()
			l.until("撤销后仍在原交付页", func(v status) bool {
				return len(v.Held) == 0 && v.wait() == "deliver" && v.Gate.Wait.ID == s.Gate.Wait.ID
			})
			if pane := l.pane("run"); pane == nil || pane.Pid != b.Pid {
				t.Fatal("lost original run process")
			}
			old := invoke(false, "rex", "act", "waiting", l.task, rows[0].Version, rows[0].Actions[0].Key, "")
			if !strings.Contains(string(old), "这一版已经变了") {
				t.Fatalf("expected stale recovery option, got %s", old)
			}
		}
	}
	cert := v.Reports["1/1/review"]
	r, err := flow.Restore(dir, cert)
	l.ok(err)
	if !r.Book.Ledger.Passed() || r.Book.Ledger.ReviewCount() != 2 || len(r.Book.Advice) != 1 || r.Book.Advice[0].ID != "F2" || !slices.Contains(cert.Pins, s.Gate.Wait.Key.Code) {
		t.Fatal(r)
	}
	// No detached caller may replay a model request.
	cmd := exec.Command(l.fw, "stage", l.task, "review", cert.Key)
	cmd.Env = append(l.env(), "FW_OUT="+dir+cert.Dir)
	if b, e := cmd.CombinedOutput(); e == nil || !strings.Contains(string(b), "登记") {
		t.Fatalf("unregistered stage %s %v", b, e)
	}
	if mode == "folder" {
		l.arm("judge", "folder-exchanged", 1)
		l.ctl("merge", task.Num(s.Gate.Wait.ID))
		l.wasKilled()
		l.until("确认原目录和备份", func(v status) bool { return v.Gate.Done })
		var done task.State
		l.ok(task.ReadJSON(dir+"state.json", &done))
		d := done.Delivery
		if d == nil || d.Status != task.Applied || d.Folder != root || d.Backup != o.Folder.Backup(*d) || done.Delivered != s.Gate.Wait.Key.Code || read(root+"/code.txt") != "correct" || read(d.Backup+"/code.txt") != "开工" {
			l.fail("文件夹交付收据不符 %+v", d)
		}
		if _, e := os.Lstat(root + "/.git"); !os.IsNotExist(e) {
			l.fail("在原目录初始化了 Git")
		}
		l.do("stop")
		return
	}
	if mode == "integrate" || mode == "again" {
		l.write(root+"/other", "new")
		git("add", "other")
		git("commit", "-qm", "advance")
	}
	before := git("rev-parse", "main")
	id := s.Gate.Wait.ID
	if mode == "push" {
		var latest task.State
		load := func() bool { latest = task.State{}; return task.ReadJSON(dir+"state.json", &latest) == nil }
		l.do("shelve", task.Num(id))
		if !load() || latest.Shelved != id || latest.Gate.Done {
			l.fail("未保留待交付页")
		}
		l.do("unshelve", task.Num(id))
		if c, _ := l.ctl("pr", task.Num(id)); c == 0 {
			l.fail("未推送就开合并请求")
		}
		if c, _ := l.ctl("push", task.Num(id+1)); c == 0 {
			l.fail("能推送旧页")
		}
		git("remote", "set-url", "origin", l.dir+"/other.git")
		if c, _ := l.ctl("push", task.Num(id)); c == 0 {
			l.fail("推送目的地变化仍能推送")
		}
		git("remote", "set-url", "origin", bare)
		l.arm("stage", "publish-before-receipt", 1)
		l.do("push", task.Num(id))
		l.poll("丢了推送回执", func() bool { return load() && latest.Public != nil && !latest.Public.Pending })
		l.wasKilled()
		first := *latest.Public
		if first.Pushed || first.Problem == "" || git("--git-dir="+bare, "rev-parse", first.Ref) != first.End {
			l.fail("回执丢失后误报成功或没有推送 %+v", first)
		}
		l.killJudge()
		l.untilWait("deliver")
		l.do("push", task.Num(id))
		l.poll("确认上一次结果", func() bool {
			return load() && latest.Public != nil && !latest.Public.Pending && latest.Public.Request != first.Request
		})
		if p := latest.Public; !p.Pushed || p.Problem != "" || p.End != first.End || p.Ref != first.Ref || p.URL != "" || git("rev-parse", "main") != before || git("--git-dir="+bare, "rev-parse", p.Ref+"^{tree}") != s.Gate.Wait.Key.Code || latest.Gate.Done {
			l.fail("推送回执与分支不符 %+v", p)
		}
	}
	if mode == "restart" {
		l.arm("judge", "delivery-applied", 1)
	}
	if mode == "direct" {
		name := dir + cert.Dir + "/receipt.json"
		orig := read(name)
		l.write(name, orig+" ")
		if code, msg := l.ctl("merge", task.Num(id)); code == 0 || !strings.Contains(msg, "收据") || git("rev-parse", "main") != before {
			l.fail("篡改的收据没有被拒绝 %d %s", code, msg)
		}
		l.write(name, orig)
	}
	var code int
	var msg string
	if mode == "moved" {
		l.write(l.home+"/kill.json", `{"inst":"judge#1","name":"delivery-before-apply","n":1,"do":"stop"}`)
		done := make(chan struct{})
		go func() {
			defer close(done)
			code, msg = l.ctl("merge", task.Num(id))
		}()
		v := l.pausedAt("judge#1", "delivery-before-apply")
		l.write(root+"/other", "new")
		git("add", "other")
		git("commit", "-qm", "concurrent work")
		before = git("rev-parse", "main")
		if born(v.Pid) != v.Born {
			l.fail("裁判已经变化")
		}
		l.ok(unix.Kill(v.Pid, unix.SIGCONT))
		<-done
	} else {
		code, msg = l.ctl("merge", task.Num(id))
	}
	if mode == "again" {
		s = l.until("新交付页", func(v status) bool { return v.wait() == "deliver" && v.Gate.Wait.ID != id || len(v.Held) > 0 })
		if code == 0 || s.wait() != "deliver" || git("rev-parse", "main") != before {
			l.fail("新版本未经确认合入 %d %s", code, msg)
		}
		if c, _ := l.ctl("merge", task.Num(id)); c == 0 {
			l.fail("旧的确认仍然有效")
		}
		code, msg = l.ctl("merge", task.Num(s.Gate.Wait.ID))
	}
	if mode == "restart" {
		l.wasKilled()
	} else if code != 0 && code != 5 {
		l.fail("合并 %d %s", code, msg)
	}
	l.until("已合并", func(s status) bool { return s.Gate.Done })
	var final task.State
	l.ok(task.ReadJSON(dir+"state.json", &final))
	p := final.Delivery
	if p == nil || p.Status != task.Applied || p.From != o.Commit || p.Head != before || p.End != git("rev-parse", "main") || p.Tree != git("rev-parse", "main^{tree}") || git("show", "-s", "--format=%P", p.End) != before || read(root+"/code.txt") != "correct" || final.Delivered != p.Tree || git("status", "--porcelain") != "" {
		l.fail("交付记录与提交不符 %+v", p)
	}
	if p.NeedsCheck() != (mode == "again" || mode == "integrate" || mode == "moved") {
		l.fail("复查不符 %+v", p)
	}
	if p.NeedsCheck() {
		if read(root+"/other") != "new" {
			l.fail("并行提交的内容丢失")
		}
		merged, e := flow.Restore(dir, final.Reports["1/1/integrate"])
		l.ok(e)
		if merged.Checks == nil || !merged.Book.Ledger.Passed() || merged.Book.Candidate != p.Tree || len(merged.Calls) != 1 || merged.Calls[0].Session != "review" {
			l.fail("没有在原会话复查合成版本 %+v", merged)
		}
	}
	l.settled()
	if mode == "push" {
		diff := string(invoke(true, "show", l.task, "d"))
		proof := string(invoke(true, "show", l.task, "e"))
		preview := strings.Fields(string(invoke(true, "clean", l.task)))
		key := preview[len(preview)-1]
		invoke(false, "clean", l.task, "--apply", "stale")
		// The next command will delete the task checkout. Use the same
		// invocation identity from the main directory instead.
		l.tree = root
		invoke(true, "clean", l.task, "--apply", key)
		if _, err := os.Lstat(clone); !os.IsNotExist(err) {
			l.fail("工作树没有清掉 %v", err)
		}
		if diff == "" || proof == "" || !strings.Contains(diff, "correct") || !strings.Contains(proof, "A1") ||
			!strings.Contains(string(invoke(true, "show", l.task, "d")), "correct") ||
			!strings.Contains(string(invoke(true, "show", l.task, "e")), "A1") {
			l.fail("清理后改动或证据丢失")
		}
	}
}

type discussion struct {
	auto, amend, art, split, blocks bool
	pauseBeforeApply                bool
}

func TestDiscussAndApprove(t *testing.T) { discussProject(t, discussion{}) }
func TestDiscussAutomatic(t *testing.T)  { discussProject(t, discussion{auto: true}) }
func TestDiscussAmend(t *testing.T)      { discussProject(t, discussion{auto: true, amend: true}) }
func TestDiscussSignDesign(t *testing.T) { discussProject(t, discussion{art: true}) }
func TestDiscussProject(t *testing.T)    { discussProject(t, discussion{blocks: true}) }
func TestDiscussSegments(t *testing.T) {
	t.Run("restart", func(t *testing.T) { discussProject(t, discussion{split: true}) })
	t.Run("late-reply", func(t *testing.T) { discussProject(t, discussion{split: true, pauseBeforeApply: true}) })
}

// A slow merge can be in the content scan or already processing the
// request. Capture its identity now, independently of the eventual reply.
func (l *lab) pendingSegmentMerge(page, out string) string {
	l.Helper()
	l.checkMergeTimeout(out)
	_, detail, _ := strings.Cut(strings.TrimSpace(out), "\n")
	if detail != "正在核对工作目录内容" {
		age, ok := strings.CutPrefix(detail, "尚未收到答复，裁判在处理请求，这一步已用 ")
		// The reported phase can predate this client. Its wall clock
		// is independent of the monotonic ten-second wait below.
		d, err := time.ParseDuration(age)
		if !ok || err != nil || d < 0 || d%time.Millisecond != 0 || d.String() != age {
			l.fail("分段合并进度不符：%s", out)
		}
	}
	files, err := filepath.Glob(l.taskDir() + "/in/*.json")
	l.ok(err)
	var id string
	for _, file := range files {
		var m task.Message
		if err := task.ReadJSON(file, &m); os.IsNotExist(err) {
			continue
		} else if err != nil {
			l.fail("读合并请求：%v", err)
		}
		if m.Op == "merge" {
			if id != "" || !slices.Equal(m.Args, []string{page}) {
				l.fail("分段合并请求重复或错页：%s %v", id, m.Args)
			}
			id = filepath.Base(file)
		}
	}
	if id != "" {
		return id
	}
	// It may have been answered between the timeout and the inbox read.
	var v task.State
	l.ok(task.ReadJSON(l.taskDir()+"/state.json", &v))
	d := v.Delivery
	if d == nil || d.Status != task.Applied || task.Num(d.Page) != page || d.Request == "" || !l.mergesTaken(page)[d.Request] {
		l.fail("超时的分段合并既不在收件箱，也没有受理记录")
	}
	return d.Request
}

// The control client has already returned. The plan is durable but the
// branch must still point at its original head. Only resume our own judge.
func (l *lab) resumeSegmentMerge(before, current, request string, out []byte) {
	l.Helper()
	var v victim
	l.ok(task.ReadJSON(l.home+"/stopped", &v))
	plans, merges := l.s5Events("delivery.plan"), l.s5Events("ctl.merge")
	_, judge := l.runs()
	if v.Pid <= 1 || v.Pid != judge || !strings.HasPrefix(v.Inst, "judge#") || v.Name != "delivery-before-apply" || v.Born == 0 || born(v.Pid) != v.Born {
		l.fail("找不到停在交付前的裁判：%+v", v)
	}
	l.ok(unix.Kill(v.Pid, unix.SIGCONT))
	if request == "" || plans != 1 || merges != 0 || current != before || !bytes.Contains(out, []byte("尚未收到答复，裁判在处理请求，")) {
		l.fail("分段合并超时时计划 %d 份、合并 %d 次、原分支 %s、当前 %s：%s", plans, merges, before, current, out)
	}
}

func discussProject(t *testing.T, scenario discussion) {
	auto, amend, art, split, blocks := scenario.auto, scenario.amend, scenario.art, scenario.split, scenario.blocks
	l := newLab(t, "claude", host())
	script, err := os.ReadFile("testdata/approval_client.py")
	l.ok(err)
	exe := l.dir + "/client-fixture"
	l.ok(os.WriteFile(exe, script, 0700))
	root := l.tree
	git := func(args ...string) string {
		c := exec.Command("/usr/bin/git", append([]string{"-c", "core.hooksPath=/dev/null", "-c", "user.name=t", "-c", "user.email=t@example.org", "-c", "commit.gpgSign=false"}, args...)...)
		c.Dir = root
		b, e := c.CombinedOutput()
		if e != nil {
			t.Fatalf("%v %s %v", args, b, e)
		}
		return strings.TrimSpace(string(b))
	}
	l.write(l.tree+"/test_word.py", "import unittest, pathlib\nclass Words(unittest.TestCase):\n def test_word(self): self.assertIn(pathlib.Path('code.txt').read_text(), ['partial','correct'])\n")
	git("add", "test_word.py")
	git("commit", "-qm", "red")
	const command = "/usr/bin/python3 -B -m unittest discover -v"
	const page = `# Word
原话：显示正确的词
交：代码
大小：小
样子：不用 不含界面
碰到：code.txt test_word.py
## 要做
- R1 存入正确的单词
## 验收
- A1 [检查，现在不过] ` + command + ` （R1）
  - A1.1 单词合法
- A2 [评审] 单词完整 （R1）
`
	l.write(l.home+"/config.toml", fmt.Sprintf("[clients.claude]\nprogram = %q\n[clients.codex]\nprogram = %q\n", exe, exe))
	l.write(l.dir+"/project.toml", "[git]\nfrom='main'\ninto='main'\n[check.all]\nrun='"+command+"'\n[paths]\ntests=['test_*.py']\n")
	run := func(args ...string) ([]byte, error) {
		cmd := exec.CommandContext(t.Context(), l.fw, args...)
		cmd.Dir = l.tree
		cmd.Env = append(l.env(), "HOME="+l.dir+"/user")
		return cmd.CombinedOutput()
	}
	invoke := func(ok bool, args ...string) []byte {
		t.Helper()
		b, e := run(args...)
		if ok != (e == nil) {
			t.Fatalf("%v: %v %s", args, e, b)
		}
		return b
	}

	l.write(l.home+"/fixture.md", page)
	args := []string{"start", l.task, "--repo", ".", "--project", l.dir + "/project.toml", "--request", "显示正确的词"}
	var imported struct{ ID string }
	if blocks {
		prepareMap(l, page)
		args = append(args, "--large")
		defer stopParts(l)
	}
	if split {
		l.write(l.home+"/config.toml", fmt.Sprintf("[clients.claude]\nprogram = %q\n[clients.codex]\nprogram = %q\n[clients.agy]\nprogram = %q\n", exe, exe, exe))
		args = append(args, "--large")
		l.write(l.home+"/split", "yes")
		raw := strings.NewReplacer("大小：小", "大小：大 需要两次独立交接", "碰到：code.txt", "碰到：code.txt label.txt", "## 验收", "- R2 给单词添加标签\n## 验收").Replace(page)
		l.write(l.home+"/fixture.md", raw+"- A3 [评审] 标签符合要求（R2）\n## 分段\n- S1 单词（R1）\n- S2 标签（R2）\n")
	}
	if art {
		source := l.dir + "/export"
		l.ok(os.Mkdir(source, 0700))
		l.write(source+"/design.json", `{"source":"stitch","audience":"写作练习者","goal":"显示正确的词","entry":"word.html","pages":[{"id":"P1","title":"单词","empty":"a.png","working":"b.png","error":"c.png","done":"d.png"}]}`)
		l.write(source+"/word.html", "<!doctype html><button>Word</button>")
		for i, n := range []string{"a", "b", "c", "d"} {
			im := image.NewRGBA(image.Rect(0, 0, 56, 56))
			im.Set(i, i, color.White)
			var data bytes.Buffer
			l.ok(png.Encode(&data, im))
			l.write(source+"/"+n+".png", data.String())
		}
		l.ok(json.Unmarshal(invoke(true, "design", "import", source), &imported))
		if len(imported.ID) != 64 {
			l.fail("没有稿号")
		}
		only := strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(page, "交：代码", "交：设计稿"), "大小：小", "大小：中"), "样子：不用 不含界面", "样子：要出稿")
		only = only[:strings.Index(only, "- A1")] + "- A1 [评审] 读得清单词 （R1）\n"
		l.write(l.home+"/fixture.md", only)
		args = append(args, "--design", imported.ID)
	}
	if auto {
		args = append(args, "--unattended")
		args[len(args)-2] += " revise"
	}
	invoke(true, args...)
	state := l.home + "/tasks/" + l.task + "/state.json"
	l.tree = l.home + "/work/" + l.task + "/tree"
	get := func() task.State {
		var v task.State
		l.ok(task.ReadJSON(state, &v))
		return v
	}
	await := func(phase string) task.State {
		l.poll(phase, func() bool {
			v := get()
			if len(v.Held) > 0 || v.Plan.Phase == task.PlanHeld {
				l.fail("unexpected hold %+v %v %s", v.Plan, v.Held, v.Line)
			}
			return v.Plan.Phase == phase && (phase != task.Chatting || v.Plan.Version != "" && v.Plan.Turn == "")
		})
		return get()
	}
	if blocks {
		approveMap(l, root, get, await, invoke)
		return
	}
	if split {
		p := await(task.Chatting).Plan
		invoke(true, "ctl", "submit", l.task, p.Version)
		l.poll("另一稿对照", func() bool {
			v := get()
			if len(v.Held) > 0 || v.Plan.Phase == task.PlanHeld {
				l.fail("comparison hold %+v", v.Plan)
			}
			return v.Plan.Phase == task.Chatting && v.Plan.Version != p.Version && v.Plan.Version != "" && v.Plan.Turn == ""
		})
		invoke(true, "ctl", "submit", l.task, get().Plan.Version)
		q := await(task.PlanWaiting).Plan
		invoke(true, "ctl", "approve", l.task, q.Report)
		await(task.PlanApproved)
		// Each handoff and the failed aggregate check must actually occur.
		// A stalled stage still has the same deadline as any single review.
		for _, segment := range []int{1, 2} {
			l.poll("验收通过并交接第"+task.Num(segment)+"段", func() bool {
				v := get()
				key := task.Num(segment) + "/1/review"
				return v.Gate.Segment > segment && v.CurrentBuild != nil && v.Reports[key].Order == v.CurrentBuild.Order
			})
		}
		l.poll("整体退回最后一段", func() bool {
			v := get()
			return v.Gate.Segment == 3 && v.Rounds >= 3 && v.Reports["3/1/review"].Order != "" && read(root+"/code.txt") == "开工"
		})
		n := l.untilWait("deliver")
		v := get()
		if v.CurrentBuild == nil || v.CurrentBuild.Segments != 2 || v.Gate.Segment != 3 || v.Gate.Launch != 2 || v.Rounds != 4 || v.Plan.Automatic || v.Plan.Calls != 2 {
			l.fail("segment turnover %+v", v)
		}
		for _, key := range []string{"1/1/review", "2/1/review", "3/1/review"} {
			if v.Reports[key].Order != v.CurrentBuild.Order {
				t.Fatal(key)
			}
		}
		if read(root+"/code.txt") != "开工" || read(l.tree+"/label.txt") != "complete" {
			t.Fatal("incorrect candidate")
		}
		if v.Gate.Wait == nil || v.Gate.Wait.ID != n || v.Gate.Wait.Key == nil {
			l.fail("分段交付缺少原页")
		}
		page := task.Num(n)
		candidate, before := v.Gate.Wait.Key.Code, git("rev-parse", "main")
		if scenario.pauseBeforeApply {
			l.write(l.home+"/kill.next", `{"role":"judge","name":"delivery-before-apply","n":1,"do":"stop"}`)
			l.ok(os.Rename(l.home+"/kill.next", l.home+"/kill.json"))
		} else {
			l.killJudge()
		}
		started := time.Now()
		var pending string
		out, err := run("ctl", "merge", l.task, page)
		if err != nil {
			exit, ok := err.(*exec.ExitError)
			if !ok || exit.ExitCode() != 5 || time.Since(started) < 10*time.Second {
				l.fail("分段合并：%v %s", err, out)
			}
			pending = l.pendingSegmentMerge(page, string(out))
		}
		if scenario.pauseBeforeApply {
			l.resumeSegmentMerge(before, git("rev-parse", "main"), pending, out)
		}
		// A timeout leaves the same request in flight. Never send it twice.
		// Require the late reply and the committed tree before accepting it.
		l.until("whole", func(v status) bool {
			if !v.Gate.Done {
				return false
			}
			if err == nil {
				return true
			}
			d := get().Delivery
			if d == nil || d.Request == "" || d.Request != pending {
				l.fail("分段交付缺少原请求 %s：%+v", pending, d)
			}
			_, e := os.Stat(l.taskDir() + "/in/" + d.Request)
			return os.IsNotExist(e) && strings.TrimSpace(read(l.taskDir()+"/out/"+d.Request)) == `""`
		})
		done := get()
		d := done.Delivery
		if d == nil || d.Status != task.Applied || d.Page != n || d.Request == "" ||
			(err != nil && d.Request != pending) || l.s5Events("delivery.plan") != 1 ||
			l.s5Events("ctl.merge") != 1 || !l.mergesTaken(page)[d.Request] {
			l.fail("分段交付没有只办理一次原页合并：%+v", d)
		}
		if d.Head != before || d.End != git("rev-parse", "main") || git("show", "-s", "--format=%P", d.End) != before {
			l.fail("分段交付没有在原分支上生成唯一提交：%+v", d)
		}
		if d.Code != candidate || d.Tree != candidate || done.Delivered != candidate || git("rev-parse", "main^{tree}") != candidate {
			l.fail("分段交付的版本与原页或分支不符：%+v", d)
		}
		if read(root+"/code.txt") != "correct" || read(root+"/label.txt") != "complete" {
			t.Fatal("missing segment after restart")
		}
		return
	}
	if art {
		v := await(task.Chatting)
		invoke(true, "ctl", "submit", l.task, v.Plan.Version)
		q := await(task.PlanWaiting).Plan
		invoke(false, "ctl", "tier", l.task, q.Report, "难")
		invoke(false, "ctl", "approve", l.task, "stale")
		l.killJudge()
		invoke(true, "ctl", "approve", l.task, q.Report)
		s := await(task.PlanApproved)
		if !s.Finished() || s.Plan.Signed != imported.ID || s.Plan.Calls != 2 || s.Plan.Automatic || s.Rounds != 0 {
			l.fail("wrong receipt %+v", s.Plan)
		}
		l.killJudge()
		invoke(false, "ctl", "merge", l.task, "1")
		restored := get()
		if !restored.Finished() || restored.Plan.Signed != imported.ID || read(root+"/code.txt") != "开工" {
			l.fail("失去签收")
		}
		// The planner owns .fw/plan.lock in the same control directory.
		// Check actual installation and launch evidence, including an
		// immediately exiting developer, after recovery.
		for _, path := range []string{l.tree + "/.fw/task.md", l.tree + "/.fw/agreement", l.home + "/fixture.jsonl", l.home + "/tasks/" + l.task + "/seat-dev.out"} {
			if _, e := os.Lstat(path); !os.IsNotExist(e) {
				t.Fatal("unexpected development artifact", filepath.Base(path), e)
			}
		}
		if restored.Usage == nil || restored.Usage.Reviews != 0 || restored.Usage.Turns != 0 {
			t.Fatal("unexpected developer activity")
		}
		invoke(true, "design", "show", imported.ID)
		return
	}
	if !auto {
		p := await(task.Chatting).Plan
		invoke(true, "ctl", "submit", l.task, p.Version)
		q := await(task.PlanWaiting).Plan
		if _, err := os.Stat(l.tree + "/.fw/task.md"); !os.IsNotExist(err) {
			t.Fatal("early start")
		}
		invoke(false, "ctl", "approve", l.task, "stale")
		l.killJudge()
		l.write(l.home+"/work/"+l.task+"/plan/.fw/draft/task.md", page+"\n")
		invoke(false, "ctl", "approve", l.task, q.Report)
		l.poll("edited draft", func() bool { r := get().Plan; return r.Phase == task.Chatting && r.Version != q.Version })
		invoke(true, "ctl", "submit", l.task, get().Plan.Version)
		q = await(task.PlanWaiting).Plan
		if host() == "rex" {
			id := l.pane("run").ID
			l.poll("批准面板", func() bool {
				b := string(l.rex("capture", "-b", id, "--trim"))
				return strings.Contains(b, "a 批准") && strings.Contains(b, q.Version[:12])
			})
			l.rex("send", "-b", id, "a")
			l.poll("确认批准", func() bool { return strings.Contains(string(l.rex("capture", "-b", id, "--trim")), "回车确认") })
			l.rex("send-key", "-b", id, "Enter")
		} else {
			invoke(true, "ctl", "approve", l.task, q.Report)
		}
	}
	v := await(task.PlanApproved)
	if v.CurrentBuild == nil || v.CurrentBuild.Order == "" || v.Plan.Automatic != auto || v.Plan.Round != 2 || v.Plan.Calls != 2 {
		l.fail("wrong approval %v %+v", v.CurrentBuild, v.Plan)
	}
	if auto && !strings.Contains(read(l.tree+"/.fw/task.md"), "Word revised") {
		t.Fatal("no review feedback")
	}
	l.awaitReturn(1, "检查退回")
	l.awaitReturn(2, "评审退回")
	l.untilWait("deliver")
	v = get()
	if host() == "rex" {
		l.poll("工作布局", func() bool {
			var h struct {
				WorkLayout bool
				Blocks     map[string]string
			}
			return task.ReadJSON(l.home+"/tasks/"+l.task+"/host.json", &h) == nil && h.WorkLayout && h.Blocks["dev"] != "" && h.Blocks["run"] != "" && h.Blocks["plan"] != ""
		})
	}
	if v.Rounds != 3 || v.Usage == nil || v.Usage.Calls != 4 || v.Usage.Reviews != 2 || v.Usage.Decisions != map[bool]int{true: 0, false: 1}[auto] {
		t.Fatalf("wrong rollup %v %+v", v.Rounds, v.Usage)
	}
	if read(root+"/code.txt") != "开工" || read(l.tree+"/code.txt") != "correct" {
		t.Fatal("wrong delivery")
	}
	if amend {
		old := task.Num(v.Gate.Wait.ID)
		prior := v.CurrentBuild.Order
		invoke(false, "ctl", "amend", l.task, "0", "检查完整单词")
		invoke(true, "ctl", "amend", l.task, "1", "检查完整单词，不含多余空格")
		invoke(false, "ctl", "merge", l.task, old)
		edited := await(task.Chatting)
		if edited.CurrentBuild.Order != prior || edited.Plan.Automatic || read(root+"/code.txt") != "开工" {
			l.fail("修改尚未得到批准")
		}
		invoke(true, "ctl", "submit", l.task, edited.Plan.Version)
		pending := await(task.PlanWaiting)
		invoke(false, "ctl", "approve", l.task, v.Plan.Report)
		l.killJudge()
		invoke(true, "ctl", "approve", l.task, pending.Plan.Report)
		v = await(task.PlanApproved)
		if v.CurrentBuild.Order == prior || v.Gate.Contract != 2 || v.Plan.Automatic || v.Plan.Round != 3 {
			l.fail("修订未生效 %+v", v.Plan)
		}
		invoke(false, "ctl", "merge", l.task, old)
		l.untilWait("deliver")
		v = get()
		if v.Rounds <= 3 || task.Num(v.Gate.Wait.ID) == old || v.Reports["1/2/review"].Order != v.CurrentBuild.Order || !strings.Contains(read(l.tree+"/.fw/task.md"), "Word amended") {
			l.fail("旧结论放过了新版 %+v", v.Plan)
		}
	}
	invoke(true, "ctl", "merge", l.task, fmt.Sprint(v.Gate.Wait.ID))
	l.until("merged", func(v status) bool { return v.Gate.Done })
	if read(root+"/code.txt") != "correct" {
		t.Fatal("approval did not deliver")
	}
	if amend {
		verifyReflection(l, invoke)
	}
}

func prepareMap(l *lab, raw string) {
	first := strings.Replace(raw, "原话：", "属于：T1 第 1 块\n原话：", 1)
	l.write(l.home+"/first.md", first)
	second := strings.NewReplacer("第 1 块", "第 2 块", "R1", "R2", "存入正确的单词", "添加标签", "现在不过", "现在就过", "单词完整", "标签完整", "碰到：code.txt test_word.py", "碰到：label.txt", "大小：小", "大小：中").Replace(first)
	l.write(l.home+"/second.md", second)
	l.write(l.home+"/fixture.md", `# Word
原话：显示正确的词
交：总图
大小：超大
不出另一稿：指定两次交付次序
样子：不用 终端文本
## 要做
- R1 存入正确的单词
- R2 添加标签
## 验收
- A1 [评审] 单词正确（R1）
- A2 [评审] 标签完整（R2）
`)
	m := atlas.Map{Goal: "两个提交", Why: "先词再标签", Interfaces: []string{"code.txt"}, Blocks: []atlas.Block{
		{ID: "B1", Title: "单词", Repo: "main", After: []string{}, Requirements: []string{"R1"}, Completion: "merge"},
		{ID: "B2", Title: "标签", Repo: "main", After: []string{"B1"}, Requirements: []string{"R2"}, Completion: "merge"},
	}, Excluded: []string{}}
	l.write(l.home+"/blocks", "\x60\x60\x60json\n"+string(task.JSON(m))+"\n\x60\x60\x60\n")
}
func stopParts(l *lab) {
	entries, _ := os.ReadDir(l.home + "/tasks")
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "C") {
			continue
		}
		cmd := exec.Command(l.fw, "ctl", "stop", entry.Name())
		cmd.Env = l.env()
		cmd.Dir = l.dir
		if out, e := cmd.CombinedOutput(); e != nil {
			l.Errorf("child cleanup %v %s", e, out)
		}
	}
}
func approveMap(l *lab, root string, get func() task.State, await func(string) task.State, invoke func(bool, ...string) []byte) {
	p := await(task.Chatting).Plan
	invoke(true, "ctl", "submit", l.task, p.Version)
	q := await(task.PlanWaiting).Plan
	invoke(true, "ctl", "approve", l.task, q.Report)
	await(task.PlanManaging)
	wait := func(desc string, ok func(*atlas.Board) bool) *atlas.Board {
		var v *atlas.Board
		l.poll(desc, func() bool {
			s := get()
			v = s.Plan.Board
			if v == nil || v.Problem != "" || s.Service != nil || len(s.Held) > 0 {
				l.fail("board %s %+v %v %v", s.Line, v, s.Service, s.Held)
			}
			for _, item := range v.Parts {
				if item.State == "fault" || item.Manual {
					l.fail("part %+v", item)
				}
			}
			return v.Operation == nil && ok(v)
		})
		return v
	}
	wait("第一块接手", func(b *atlas.Board) bool { return b.Part("B1").Instance != "" })
	wait("第一块过检查", func(b *atlas.Board) bool { return b.Part("B1").State == "candidate" })
	v := wait("交付和下一块的预审", func(b *atlas.Board) bool { return b.Part("B1").State == "candidate" && b.Part("B2").State == "waiting" })
	if v.Part("B2").Task != "" || read(root+"/code.txt") != "开工" {
		l.Fatal("premature hand-off")
	}
	first := v.Part("B1").Task
	var printed struct {
		Key   string       `json:"key"`
		Board *atlas.Board `json:"board"`
	}
	l.ok(json.Unmarshal(invoke(true, "map", l.task), &printed))
	if printed.Key != v.Key() || printed.Board.Key() != v.Key() {
		l.Fatal("read-only board did not supply the confirmed key")
	}
	l.killJudge()
	invoke(false, "ctl", "chain", l.task, "stale", "B1", "B2")
	invoke(true, "ctl", "chain", l.task, v.Key(), "B1", "B2")
	wait("带着真实起点开第二块", func(b *atlas.Board) bool { return b.Part("B2").Instance != "" })
	next := wait("有条件开工", func(b *atlas.Board) bool { return b.Part("B1").State == "done" && b.Part("B2").State == "candidate" })
	if first != next.Part("B1").Task || next.Part("B2").Task != v.Part("B2").Slot || read(root+"/code.txt") != "correct" {
		l.Fatal("lost reservation")
	}
	invoke(false, "ctl", "chain", l.task, v.Key(), "B1", "B2")
	invoke(true, "ctl", "ship", l.task, next.Key(), "B2")
	done := wait("整体核对", func(b *atlas.Board) bool { return b.Finished })
	if done.Audit != "passed" || len(done.Proof) != 64 || read(root+"/label.txt") != "complete" {
		l.Fatal(done)
	}
	if entries, e := os.ReadDir(l.home + "/tasks"); e != nil || len(entries) != 3 {
		l.Fatalf("extra tasks %v %v", e, entries)
	}
}

func verifyReflection(l *lab, invoke func(bool, ...string) []byte) {
	l.Helper()
	file := l.dir + "/reflect"
	l.ok(os.WriteFile(file, []byte(`#!/usr/bin/python3 -B
import json,pathlib,sys
assert sys.argv[1:7]==["--no-server","--disable-slash-commands","--agent","fw-lessons","--model","gemini-helium-medium"]
assert "tools: []" in pathlib.Path(".agents/agents/fw-lessons.md").read_text()
assert not pathlib.Path("code.txt").exists()
rows=json.loads(sys.argv[-1].splitlines()[-1])
[item]=[x for x in rows if x["kind"]=="amend"]
assert item["text"]=="检查完整单词，不含多余空格"
reply=dict(items=[dict(event=item["event"],quote="不含多余空格",when="输出单词",practice="核对首尾空白")])
print(json.dumps(dict(status="SUCCESS",conversation_id="lesson",response=json.dumps(reply))))
`), 0700))
	l.write(l.home+"/config.toml", fmt.Sprintf("[clients.agy]\nprogram=%q\n", file))
	var v lesson.View
	l.ok(json.Unmarshal(invoke(true, "learn", l.task, "propose"), &v))
	if len(v.Items) != 1 || v.Items[0].State != "pending" {
		l.Fatal("missing correction", v)
	}
	key := v.Items[0].ID
	l.killJudge()
	invoke(false, "learn", l.task, "accept", "obsolete")
	l.ok(json.Unmarshal(invoke(true, "learn", l.task, "accept", key), &v))
	if v.Items[0].State != "accepted" {
		l.Fatal(v)
	}
	l.ok(os.Remove(file))
	l.ok(json.Unmarshal(invoke(true, "learn", l.task, "propose"), &v))
	if v.Items[0].State != "accepted" || v.Items[0].ID != key {
		l.Fatal("repeated model call or changed advice")
	}
	l.ok(json.Unmarshal(invoke(true, "learn", l.task, "forget", key), &v))
	if v.Items[0].State != "forgotten" {
		l.Fatal(v)
	}
	invoke(false, "learn", l.task, "accept", key)
}

// Count deliveries from the other side of the hook, independently of the
// usage projection. A stale question is discarded, not a fresh allowance.
func checkTurnBudget(l *lab) {
	l.do("answer", task.Num(l.untilWait("question")), "1")
	check := func(limit int) {
		l.poll("开发轮次用尽后暂停", func() bool {
			var s task.State
			if task.ReadJSON(l.home+"/tasks/"+l.task+"/state.json", &s) != nil {
				return false
			}
			rows := strings.Fields(read(l.home + "/turns"))
			if len(rows) > 2*limit {
				l.fail("次数用尽后仍收到下一封信 %v", rows)
			}
			if s.Usage == nil || s.Usage.Turns < limit || s.Service == nil {
				return false
			}
			if s.Service.Kind != task.Budget || !s.Gate.Paused || s.Usage.Spent().Calls != limit || s.Granted.Calls != limit-3 ||
				len(rows) != 2*limit || rows[1] != "first" || rows[0] == rows[2] {
				l.fail("本轮上限或收信记录不符 %v %+v %+v", rows, s.Usage, s.Service)
			}
			for i := 2; i < len(rows); i += 2 {
				if rows[i] != rows[2] || rows[i+1] != "answer" {
					l.fail("重复问题改变了已答复的信 %v", rows)
				}
			}
			return true
		})
	}
	check(3)
	l.killJudge()
	check(3)
	l.do("resume")
	check(6)
}
