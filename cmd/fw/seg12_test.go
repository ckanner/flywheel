package main

import (
	"os"
	"os/exec"
	"testing"

	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/task"
)

// 第 12 段：做决定之前，最后再看一眼它依据的东西。3a 的另一面：列格期间只改了用例表（代码没动），
// 合并照样要按列完以后的那一份算，用例表变了就不交付；什么都没变的对照组照常合并。
func TestMergeRechecksTableAfterListingPanes(t *testing.T) {
	for what, script := range map[string]string{
		"只改用例表": "mkdir -p \"$TREE/.fw\"; printf '{\"新的一条\":\"要加\"}' > \"$TREE/.fw/cases.json\"\n",
		"什么都没变": "",
	} {
		j := newJudge(t)
		task.Must(exec.Command("git", "init", "-q", task.Config.Tree).Run())
		task.Put(task.Config.Tree+"/code", []byte("A"), 0600)
		task.Put(task.Config.Tree+"/.fw/cases.json", []byte(`{"原来的":"一条"}`), 0600)
		t.Setenv("FW_HOST", "sim")
		t.Setenv("FW_REX", task.Home+"/simulator")
		t.Setenv("REX_SERVER", "fake-only")
		t.Setenv("TREE", task.Config.Tree)
		task.Put(os.Getenv("FW_REX"), []byte("#!/bin/sh\n"+script+"echo '{\"blocks\":[{\"block_id\":\"w\"},{\"block_id\":\"d\"}]}'\n"), 0700)
		j.h = host.FromEnv()
		j.h.Register()
		j.h.Session = "s"
		j.h.Blocks["dev"], j.h.Blocks["run"] = "d", "w"
		a := j.snapshot()
		j.record("restart", facts{})
		j.record("step", facts{Code: a.Code, Table: a.Table})
		j.record("step", facts{Code: a.Code, Table: a.Table, Receipt: j.Gate.Letter.ID})
		j.record("check.result", facts{Result: &result{Fails: []issue{}}})
		j.record("review.result", facts{Result: &result{Open: []issue{}}})
		j.record("step", facts{Code: a.Code, Table: a.Table})
		if j.Gate.Wait == nil || j.Gate.Wait.Kind != "deliver" {
			t.Fatalf("%s：没摆出交付页：%+v", what, j.Gate.Wait)
		}
		saveIn(task.Dir+"in/merge.json", task.Message{Op: "merge", Args: []string{task.Num(j.Gate.Wait.ID)}})
		j.input(task.Files("in"))
		b, err := os.ReadFile(task.Config.Tree + "/.fw/cases.json") // 直接看文件，不问正在验的那一份
		task.Must(err)
		changed := what != "什么都没变"
		if (string(b) != `{"原来的":"一条"}`) != changed {
			t.Fatalf("%s：没摆成要验的样子，用例表现在是 %s", what, b)
		}
		if changed && j.Gate.Done {
			t.Errorf("%s：验过的是原来的用例表，列格期间换了一份，还是记成已交付", what)
		}
		if !changed && !j.Gate.Done {
			t.Errorf("%s：什么都没变，合并却没成（对照组）", what)
		}
	}
}
