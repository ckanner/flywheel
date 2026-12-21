package proc

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/task"
)

// 来问的人问完就被杀了（你关了面板、按了 Ctrl-C）：没人来取的答复不能一直留着。
func TestAbandonedProbeLeavesNothing(t *testing.T) {
	_, j := s8Home(t)
	stop := j.Listen()
	for name, why := range map[string]string{"收下了.json": "", "没收.json": "原因"} { // 普通请求的答复不归这里管
		task.Save(task.Dir+"out/"+name, why)
	}
	for range 5 {
		task.Post("in/probe/", task.Message{Op: "probe", JudgeGen: "j1"}) // 问完就没了，没人收答复
	}
	waitFor(t, func() bool { l, _ := task.List("in/probe"); return len(l) == 0 })
	stop()
	next := j // 接班的裁判也该清掉上一代留下的
	next.Gen = "j2"
	r := Registration()
	r.JudgeGen = "j2"
	task.Save(task.Dir+"run.json", r)
	task.Save(task.Dir+"judge.json", next)
	defer next.Listen()()
	left := 0
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		left = 0
		filepath.WalkDir(task.Dir+"out", func(_ string, d os.DirEntry, _ error) error {
			if d != nil && !d.IsDir() && d.Name() != "收下了.json" && d.Name() != "没收.json" {
				left++
			}
			return nil
		})
		if left == 0 {
			var a, b string
			if !task.Read(task.Dir+"out/收下了.json", &a) || !task.Read(task.Dir+"out/没收.json", &b) || a != "" || b != "原因" {
				t.Errorf("连普通请求的答复也动了：%q %q", a, b)
			}
			return
		}
	}
	t.Errorf("没人来取的答复留下了 %d 份，以后也没人删", left)
}
