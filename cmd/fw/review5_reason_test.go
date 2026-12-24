package main

import (
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 原则四：知道的原因带到人眼前。检查没跑成，两次以后停下来叫人：现状里要说得出是怎么没成的（退出几、被什么杀的、
// 结果缺在哪），和去哪个文件看它自己说的话。只说一句“检查跑不通”，人不知道从哪看起。
func TestFailedCheckSaysHowItFailed(t *testing.T) {
	fw := filepath.Join(t.TempDir(), "fw")
	if out, err := exec.Command("go", "build", "-o", fw, ".").CombinedOutput(); err != nil {
		t.Fatalf("编不出 fw：%v\n%s", err, out)
	}
	for what, c := range map[string]struct{ script, says, file string }{
		"自己退出 7":    {`echo 缺依赖 >&2; exit 7`, `\b7\b`, "command.out"},
		"被强杀":       {`kill -9 $$`, `(?i)kill|\b9\b|杀`, "command.out"},
		"退出 0 没结果":  {`true`, `结果`, "result.json"},
		"结果不是 JSON": {`echo 不是 > "$FW_OUT/result.json"`, `(?i)invalid|JSON|无效|解不开|读取`, "result.json"},
		"少写一样":      {`echo '{}' > "$FW_OUT/result.json"`, `\bfails\b`, "result.json"},
		"有一条没写编号":   {`echo '{"fails":[{"text":"缺依赖"}]}' > "$FW_OUT/result.json"`, `\bid\b`, "result.json"},
		"有一条没写说明":   {`echo '{"fails":[{"id":"x1"}]}' > "$FW_OUT/result.json"`, `\btext\b`, "result.json"},
		"两条编号一样":    {`echo '{"fails":[{"id":"x1","text":"甲"},{"id":"x1","text":"乙"}]}' > "$FW_OUT/result.json"`, `\bx1\b`, "result.json"},
	} {
		t.Run(what, func(t *testing.T) {
			j := s4Judge(t)
			task.Self = fw // 检查的组长由 fw 来当
			task.Save(task.Dir+"judge.json", proc.Judge{Record: proc.Self(), Gen: "j1"})
			task.Config.Check = []string{"/bin/sh", "-c", c.script}
			task.Put(task.Config.Tree+"/code", []byte("A"), 0o600)
			v := j.snapshot()
			at := facts{Code: v.Code, Table: v.Table}
			j.record("step", at)
			done := at
			done.Receipt = j.Gate.Letter.ID
			j.record("step", done)
			for range 2 {
				if j.Stage != "check" {
					t.Fatalf("没摆成要验的样子：该在查，实际 %q", j.Stage)
				}
				j.start(v)
				for end := time.Now().Add(20 * time.Second); !j.job.Done(); time.Sleep(10 * time.Millisecond) {
					if time.Now().After(end) {
						t.Fatal("检查一直没跑完")
					}
				}
				d := j.completed()
				if tree := j.releaseJob(); tree != "" {
					removeTree(tree)
				}
				d.Code, d.Table = v.Code, v.Table
				j.record("check.result", *d)
			}
			if !j.Gate.Paused {
				t.Fatal("没摆成要验的样子：两次没跑成，该停下来叫人")
			}
			said := j.warnings() + "\n" + j.Problem
			if strings.Contains(said, "结果缺失、字段无效或编号重复") {
				t.Errorf("三种毛病还是一句话说：%q", said)
			}
			if !regexp.MustCompile(c.says).MatchString(strings.ReplaceAll(said, task.Dir, "")) || !strings.Contains(said, c.file) {
				t.Errorf("停下来叫人，现状里说的是 %q：该说得出怎么没成的（%s）、去哪看（%s）", said, c.says, c.file)
			}
		})
	}
}
