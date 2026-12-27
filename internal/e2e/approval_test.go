package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/flow"
	"github.com/ckanner/flywheel/internal/task"
)

// Check the real seat, job registration, stage command and replay across
// process boundaries. Only the official client processes are substituted.
func TestApprovedNativeLoop(t *testing.T) {
	l := newLab(t, "claude", host())
	script, err := os.ReadFile("testdata/approval_client.py")
	l.ok(err)
	exe := l.dir + "/client-fixture"
	l.ok(os.WriteFile(exe, script, 0700))
	git := func(args ...string) string {
		c := exec.Command("/usr/bin/git", append([]string{"-c", "core.hooksPath=/dev/null", "-c", "user.name=t", "-c", "user.email=t@example.org", "-c", "commit.gpgSign=false"}, args...)...)
		c.Dir = l.tree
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
	l.write(l.dir+"/task.md", page)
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
	prep := invoke(true, "prepare", l.task, "--repo", ".", "--page", l.dir+"/task.md", "--project", l.dir+"/project.toml", "--developer", "claude")
	var v0 flow.Proposal
	l.ok(json.Unmarshal(prep, &v0))
	o := v0.Order
	if o.Root != l.tree || o.Before.Observed["A1"].OK || len(o.Before.Questions) != 0 || o.Reviewer.Door != "codex" || v0.Revision != o.Digest() {
		t.Fatal("wrong order")
	}
	if b := invoke(false, "approve", l.task, "--revision", strings.Repeat("0", 64)); !strings.Contains(string(b), "送审版本") {
		t.Fatalf("stale: %s", b)
	}
	invoke(true, "approve", l.task, "--revision", v0.Revision)
	clone := o.Tree
	l.tree = clone
	s := l.until("检查、评审、修复、待交付", func(s status) bool { return s.wait() == "deliver" || len(s.Held) > 0 })
	if s.wait() != "deliver" || len(s.Held) > 0 {
		l.fail("未到交付页 %+v", s)
	}
	if read(clone+"/code.txt") != "correct" || read(o.Root+"/code.txt") != "开工" {
		t.Fatal("wrong tree")
	}
	var v task.State
	dir := l.home + "/tasks/" + l.task + "/"
	l.ok(task.ReadJSON(dir+"state.json", &v))
	if v.Rounds != 3 {
		t.Fatalf("expected 3 submissions, got %d", v.Rounds)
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
	l.settled()
}
