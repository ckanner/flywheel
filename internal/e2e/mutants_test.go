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
// letter_version 是小模型 46 条规则里的最后一条，落在读文件的这一层。
var runtimeMutants = []struct {
	name, file, old, new, test string
	also                       [2]string // 还要一起改的另一处
}{
	{"letter_version：问题按交出来的时候算，不按信上写的版本算", "cmd/fw/events.go", `Question{Contract: q.Contract}`, `Question{Contract: g.Contract}`, "Test10QuestionFromOldContract", [2]string{}},
	{"会话正忙就拿半截代码去问裁判", "cmd/fw/judge.go", `if s.Turn == "" {`, `if true {`, "Test02FirstKnockArrivesAfterSecond",
		[2]string{"if s.Turn != \"\" {\n\t\t\treturn\n\t\t}", ""}},
	{"一轮开始时不先核对信过没过期", "cmd/fw/turn.go", `if m.PID != 0 {`, `if false {`, "Test04QueuedKnockRightAfterEdit", [2]string{}},
	{"停下的钩子不看是哪一轮的", "cmd/fw/turn.go", `if m.Op == "stop" && j.Turn == m.Turn {`, `if m.Op == "stop" {`, "Test06LateStopDuringNextTurn", [2]string{}},
	{"检查直接在工作树里跑，不用副本", "cmd/fw/jobs.go", `proc.Start(s.Stage, cmd, tree, out, env)`, `proc.Start(s.Stage, cmd, c.Tree, out, env)`, "Test07CodeChangesWhileChecking", [2]string{}},
	{"写不出合格的结果也收", "cmd/fw/jobs.go", "func (r result) valid(stage string) bool {\n", "func (r result) valid(stage string) bool {\n\tif stage != \"\" {\n\t\treturn true\n\t}\n", "Test36BrokenCheck", [2]string{}},
	{"换会话时不关旧的", "cmd/fw/judge.go", `r.Terminate()`, `_ = r`, "Test32NoProgress", [2]string{}},
	{"锁漏给了子进程", "cmd/fw/main.go", `unix.CloseOnExec(3)`, ``, "Test13BothKilled", [2]string{}},
	{"挂着等的钩子不看客户端还在不在", "internal/hook/hook.go", ` && r.Alive(); time.Sleep(50`, `; time.Sleep(50`, "Test00Plain", [2]string{}},
	{"父的没了，裁判接着跑", "cmd/fw/judge.go", `for os.Getppid() == parent {`, `for parent != 0 {`, "Test12OnlyParentKilled", [2]string{}},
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
	caught := 0
	for _, m := range runtimeMutants {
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
		c := exec.Command("go", "test", "-count=1", "-run", "^"+m.test+"$", ".")
		c.Env = append(os.Environ(), "FW_OVERLAY="+dir+"/overlay.json", "FW_E2E_HOST=none", "FW_MUTANTS=")
		out, err := c.CombinedOutput()
		switch {
		case err == nil:
			t.Errorf("没抓到：%s（%s）", m.name, m.test)
		case !strings.Contains(string(out), "--- FAIL: "+m.test) || !strings.Contains(string(out), "真的发生过的"):
			t.Errorf("没跑起来，不算抓到：%s\n%s", m.name, out)
		default:
			caught++
			t.Logf("抓到了：%s", m.name)
		}
	}
	t.Logf("改坏 %d 处，抓到 %d 处", len(runtimeMutants), caught)
}
