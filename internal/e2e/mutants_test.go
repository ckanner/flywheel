package e2e

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// 把外圈的程序改坏几处，看上面那些捣乱抓不抓得住。抓不住，说明核对是摆设。
// letter_version 是小模型 50 条规则里的一条，别的 49 条在 internal/gate，落在读文件的这一层。
var runtimeMutants = []struct {
	name, file, old, new, test string
	also                       [2]string // 还要一起改的另一处
	// 抓到它的必须是这一条核对，别的失败不算。有四处改坏的后果就是“该停的没停、该走的走不下去”，
	// 只能靠等那一个具体的状态等不到来抓；原版在同样的环境里先跑一遍是过的
	expect string
}{
	{"letter_version：问题按交出来的时候算，不按信上写的版本算", "cmd/fw/events.go", `Question{Contract: q.Contract}`, `Question{Contract: g.Contract}`, "Test10QuestionFromOldContract", [2]string{}, "拿旧约定下的问题来问你了"},
	{"会话正忙就拿半截代码去问裁判", "cmd/fw/judge.go", `if s.Turn == "" {`, `if true {`, "Test02FirstKnockArrivesWhileSecondOnTheWay",
		[2]string{"if s.Turn != \"\" {\n\t\t\treturn\n\t\t}", ""}, "会话还忙着就收了回执"},
	{"一轮开始时不先核对信过没过期", "cmd/fw/turn.go", `if m.PID != 0 {`, `if false {`, "Test04QueuedKnockRightAfterEdit", [2]string{}, "还是有效的"},
	{"停下的钩子不看是哪一轮的", "cmd/fw/turn.go", `if m.Op == "stop" && j.Turn == m.Turn {`, `if m.Op == "stop" {`, "Test06LateStopDuringNextTurn", [2]string{}, "一共该办两封信"},
	{"检查直接在工作树里跑，不用副本", "cmd/fw/jobs.go", `proc.Start(s.Stage, cmd, tree, out, env)`, `proc.Start(s.Stage, cmd, c.Tree, out, env)`, "Test07CodeChangesWhileChecking", [2]string{}, "查到一半，副本被改了"},
	{"写不出合格的结果也收", "cmd/fw/jobs.go", "func (r result) valid(stage string) bool {\n", "func (r result) valid(stage string) bool {\n\tif stage != \"\" {\n\t\treturn true\n\t}\n", "Test36BrokenCheck", [2]string{}, "等不到：停下来找你"},
	{"换会话时不关旧的", "cmd/fw/judge.go", `r.Terminate()`, `_ = r`, "Test32NoProgress", [2]string{}, "等不到：在等 stuck"},
	{"锁漏给了子进程", "cmd/fw/main.go", `unix.CloseOnExec(3)`, ``, "Test13BothKilled", [2]string{}, "等不到：在等 deliver"},
	{"挂着等的钩子越攒越多", "internal/hook/hook.go", "waiter{proc.Self(), m.PID})\n\t\tlatestWaiter(r)\n", "waiter{proc.Self(), m.PID})\n", "TestP05WaitersDoNotPileUp", [2]string{}, "挂着等的钩子还活着"},
	{"父的没了，裁判接着跑", "cmd/fw/judge.go", `for os.Getppid() == parent {`, `for parent != 0 {`, "Test12OnlyParentKilled", [2]string{}, "等不到：裁判发现父的没了"},
	// 第一轮返工改的
	{"检查没过只比编号，不比错在哪", "cmd/fw/jobs.go", `i.ID += "\x00" + i.Text`, `_ = i.Text`, "TestP03SameCheckNewError", [2]string{}, "新开了 2 个会话"},
	{"客户端起不来就一直重开", "cmd/fw/judge.go", `if s.Starts[role] >= 3 {`, `if false {`, "TestP02ClientDiesAtStart", [2]string{}, "一共重开了"},
	{"接过上一件事留下的信箱", "cmd/fw/mailbox.go", `for _, name := range []string{"inbox", "done", "question.json", "dispute.json"} {`, `for _, name := range []string{} {`, "TestP01LeftoverReceipt", [2]string{}, "start 该办 1 件，办了 0 件"},
	{"环境不清就交给检查和客户端", "internal/hook/seat.go", `if strings.HasPrefix(k, "FW_") ||`, `if true ||`, "TestP06JobEnvironment", [2]string{}, "拿到了"},
	// 第二轮返工改的
	{"整组只杀一次，不看收没收干净", "internal/proc/proc.go", "\t\t\tquiet = 0\n\t\t\tbreak\n", "\t\t\treturn\n", "TestBusyStop", [2]string{}, "结束以后组里还有活着的"},
	{"组长死了，组里剩下的就不收了", "internal/proc/proc.go", "\tif group {\n\t\tr.drain()\n", "\tif group {\n\t\tif r.Alive() {\n\t\t\tr.drain()\n\t\t}\n", "TestBusyClientKilled", [2]string{}, "结束以后组里还有活着的"},
	{"裁判没了，检查没人管", "internal/proc/job.go", "\t\t\tos.Stdin.Read(make([]byte, 1))\n\t\t\tdone <- false\n", "", "TestBusyBothKilled", [2]string{}, "结束以后组里还有活着的"},
	{"“起不来”不看活了多久", "internal/proc/guard.go", `const startupWindow = 3 * time.Second`, `const startupWindow = time.Hour`, "TestHealthyClientReopened", [2]string{}, "被停成了 [startup]"},
	{"没登记就退的不算起不来", "cmd/fw/judge.go", `if opened != 0 {`, `if opened != 0 && r.Born != 0 {`, "TestP02SeatCannotRegister", [2]string{}, "等不到：停下来找你"},
	{"三种进程的输出丢掉", "internal/proc/output.go", "\tcmd.Stdout, cmd.Stderr = f, f\n", "", "TestCrashOutputKept", [2]string{}, "报错哪儿都找不到"},
	{"检查命令的输出没有上限", "internal/proc/output.go", `const logLimit = 1 << 20`, `const logLimit = 1 << 24`, "TestCommandOutputKept", [2]string{}, "没有截住"},
	{"检查命令的输出留了开头、丢了最后", "internal/proc/output.go", `buf = append(buf[n:], buf[:n]...)`, `_ = n`, "TestCommandOutputKept", [2]string{}, "最后一行没留住"},
	{"叫醒到一半被杀，当成你自己关的", "internal/host/rex.go", `!pending && !visible`, `(!pending || true) && !visible`, "TestKilledWhileWaking", [2]string{}, "等不到：裁判又起来了"},
	{"组号给别人用了也照杀", "internal/proc/proc.go", `now.Born != 0 && now.Born != r.Born`, `now.Born < 0`, "TestSweepSparesStrangers", [2]string{}, "杀了别人的进程"},
	{"开机之前的登记也照杀", "internal/proc/proc.go", `r.Born <= bootTime()+int64(time.Second)`, `false`, "TestSweepSparesGroupsAfterReboot", [2]string{}, "杀了现在别人的进程"},
}

func TestRuntimeMutants(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range runtimeMutants {
		for _, old := range []string{m.old, m.also[0]} {
			if n := strings.Count(read(filepath.Join(root, m.file)), old); old != "" && n != 1 {
				t.Errorf("%s：原文在 %s 里出现 %d 次，要正好一次：%s", m.name, m.file, n, old)
			}
		}
	}
	if t.Failed() {
		return
	}
	if os.Getenv("FW_MUTANTS") == "" {
		t.Skip("只核对了改法还对得上原文，没有真的改坏再跑。要跑：FW_MUTANTS=1")
	}
	run := func(test, overlay string) (string, error) {
		where, host := ".", "none"
		if test == "TestKilledWhileWaking" { // 只有 Rex 里才有格子
			host = "rex"
		}
		args := []string{"test", "-count=1"}
		if strings.HasPrefix(test, "TestSweep") { // 在 internal/proc，改坏的直接编进测试
			where = "../proc"
			if overlay != "" {
				args = append(args, "-overlay="+overlay)
			}
		}
		c := exec.Command("go", append(args, "-run", "^"+test+"$", where)...)
		c.Env = append(os.Environ(), "FW_OVERLAY="+overlay, "FW_E2E_HOST="+host, "FW_BUSY=60", "FW_MUTANTS=")
		out, err := c.CombinedOutput()
		return string(out), err
	}
	// 先在同样的环境里跑原版：原版就不过，后面的“抓到”不算数
	baseline := map[string]bool{}
	for _, m := range runtimeMutants {
		if only := os.Getenv("FW_MUTANT_ONLY"); baseline[m.test] || only != "" && !strings.Contains(m.name, only) {
			continue
		}
		if out, err := run(m.test, ""); err != nil {
			t.Fatalf("原版的 %s 就不过，没法拿它验：\n%s", m.test, out)
		}
		baseline[m.test] = true
	}
	caught := 0
	for _, m := range runtimeMutants {
		if only := os.Getenv("FW_MUTANT_ONLY"); only != "" && !strings.Contains(m.name, only) {
			continue
		}
		dir := t.TempDir()
		path := filepath.Join(root, m.file)
		text := strings.Replace(read(path), m.old, m.new, 1)
		if m.also[0] != "" {
			text = strings.Replace(text, m.also[0], m.also[1], 1)
		}
		if err := os.WriteFile(dir+"/x.go", []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(map[string]any{"Replace": map[string]string{path: dir + "/x.go"}})
		if err := os.WriteFile(dir+"/overlay.json", b, 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := run(m.test, dir+"/overlay.json")
		switch {
		case err == nil:
			t.Errorf("没抓到：%s（%s）", m.name, m.test)
		case !strings.Contains(out, "--- FAIL: "+m.test) || !strings.Contains(out, m.expect):
			var why []string
			for _, line := range strings.Split(out, "\n") {
				if strings.Contains(line, "_test.go:") && !strings.Contains(line, "场地") {
					why = append(why, strings.TrimSpace(line))
				}
			}
			t.Errorf("没有撞上该撞的那条核对（%q），不算抓到：%s\n%s", m.expect, m.name, strings.Join(why, "\n"))
		default:
			caught++
			t.Logf("抓到了：%s", m.name)
		}
	}
	t.Logf("改坏 %d 处，抓到 %d 处", len(runtimeMutants), caught)
}
