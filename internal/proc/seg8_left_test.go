package proc

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/task"
)

// 来问的人问完就被杀了（你关了面板、按了 Ctrl-C）：没人来取的答复不能一直留着。
func TestAbandonedProbeLeavesNothing(t *testing.T) {
	// A probe records its actual owner. The process issuing the requests
	// must really be gone. Otherwise the answers are still in use.
	if os.Getenv("FW_PROBE_TEST_CHILD") == "post" {
		task.Init("ctl", "T1")
		for range 5 {
			task.Post("in/probe/", task.Message{Op: "probe", JudgeGen: "j1"})
		}
		return
	}
	_, j := s8Home(t)
	for name, why := range map[string]string{"收下了.json": "", "没收.json": "原因"} { // 普通请求的答复不归这里管
		task.Save(task.Dir+"out/"+name, why)
	}
	post := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestAbandonedProbeLeavesNothing$")
	post.Env = append(os.Environ(), "FW_PROBE_TEST_CHILD=post")
	if b, e := post.CombinedOutput(); e != nil {
		t.Fatalf("probe owner: %v %s", e, b)
	}
	stop := j.Listen()
	waitFor(t, func() bool { l, _ := task.List("in/probe"); return len(l) == 0 })
	stop()
	answers, e := task.List("out/probe")
	if e != nil || len(answers) != 5 {
		t.Fatalf("need all five replies before recovery: %d, %v", len(answers), e)
	}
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

func TestProbeRetainsLiveOwnerAcrossSweeps(t *testing.T) {
	_, j := s8Home(t)
	request := task.Post("in/probe/", task.Message{Op: "probe", JudgeGen: j.Gen})
	task.Reply(request, Answer{JudgeGen: j.Gen, Ready: true})
	sweepProbes(sweepProbes(nil))
	var got Answer
	if !task.Read(task.ReplyPath(request), &got) || got.JudgeGen != j.Gen || !got.Ready {
		t.Fatal("removed a live owner's reply")
	}
}
