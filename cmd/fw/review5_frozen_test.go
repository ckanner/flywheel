package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/task"
)

// 原则一：交付认的是冻结的那一份，决定点上的指纹从内容算，不许只凭文件时间沿用旧的。
// 交付页验的是 A。同一秒里看过一眼 A，再把它改成一样长的 B、把修改时间拨回原样：平常那一眼可以晚一点才发现，
// 按合并的时候不许当成还是 A。四种时间各来一遍（第五轮评审 G-F12；后三种是量“拨早索引时间”那种做法时的反例）。
// 这几条守着的是 Git 的一条内部行为（索引时间不晚于文件时间的条目要比内容）：Git 换了版本，这里会先响。
func TestMergeReadsContentNotFileTimes(t *testing.T) {
	for _, c := range []struct {
		what    string
		at      time.Time
		minimal bool   // 使用者配了 core.checkStat=minimal
		next    string // 改成什么
	}{
		{"时间拨回原样", time.Unix(1700000000, 0), false, "B"},
		{"文件时间是 1970 年第 0 秒", time.Unix(0, 0), false, "B"},
		{"文件时间早于 1970 年", time.Unix(-1000000, 0), false, "B"},
		{"配了 core.checkStat=minimal", time.Unix(1700000000, 0), true, "B"},
		{"第 0 秒又配了 minimal", time.Unix(0, 0), true, "B"},
		{"内容没变（对照）", time.Unix(1700000000, 0), false, "A"},
		{"第 0 秒、内容没变（对照）", time.Unix(0, 0), false, "A"},
	} {
		t.Run(c.what, func(t *testing.T) {
			j := r5Page(t)
			path := task.Config.Tree + "/code"
			if c.minimal {
				task.Must(exec.Command("git", "-C", task.Config.Tree, "config", "core.checkStat", "minimal").Run())
			}
			write := func(s string) {
				task.Must(os.WriteFile(path, []byte(s), 0o600))
				task.Must(os.Chtimes(path, c.at, c.at))
			}
			was := j.view.Code
			for try := 0; ; try++ { // 不靠睡等整秒：前后各看一次钟，跨了秒就重来
				if try == 20 {
					t.Fatal("没摆成要验的样子：试了 20 次总跨秒")
				}
				second := time.Now().Unix()
				write("A")
				if seen := j.snapshot().Code; seen != was {
					t.Fatalf("没摆成要验的样子：A 的指纹变了")
				}
				write(c.next)
				if time.Now().Unix() == second {
					break
				}
			}
			info, err := os.Stat(path)
			if err != nil || !info.ModTime().Equal(c.at) {
				t.Fatalf("没摆成要验的样子：文件时间该是 %v，实际 %v（%v）", c.at, info.ModTime(), err)
			}
			why := ask(t, j, "m.json", task.Message{Op: "merge", Args: []string{task.Num(j.Gate.Wait.ID)}})
			if same := c.next == "A"; j.Gate.Done != same || (why == "") != same {
				t.Errorf("验过的是 A，现在是 %s：合并收下了=%v（答复 %q），该是 %v", c.next, j.Gate.Done, why, same)
			}
		})
	}
}

// 一次决定里要用几处指纹，只从内容算一遍：大仓库上算一遍要好几秒。数的是真的调了几次写树。
func TestOneDecisionReadsContentOnce(t *testing.T) {
	j := r5Page(t)
	git, err := exec.LookPath("git")
	task.Must(err)
	bin, log := t.TempDir(), t.TempDir()+"/calls"
	task.Put(bin+"/git", []byte("#!/bin/sh\ncase \" $* \" in *' write-tree '*) echo x >> \""+log+"\";; esac\nexec \""+git+"\" \"$@\"\n"), 0o700)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	if why := ask(t, j, "m.json", task.Message{Op: "merge", Args: []string{task.Num(j.Gate.Wait.ID)}}); why != "" || !j.Gate.Done {
		t.Fatalf("没摆成要验的样子：代码没动，合并该收下：%q", why)
	}
	b, _ := os.ReadFile(log)
	if n := strings.Count(string(b), "x"); n != 1 {
		t.Errorf("一次合并把代码从头算了 %d 遍，该是 1 遍", n)
	}
}
