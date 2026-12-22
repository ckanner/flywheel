package main

import (
	"encoding/json"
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

// r5Git 换上一个假的 git：调到 when 这个子命令时先做一件事，再交给真的 git。返回真的 git。
func r5Git(t *testing.T, when, first string) (real string) {
	t.Helper()
	real, err := exec.LookPath("git")
	task.Must(err)
	bin := t.TempDir()
	task.Put(bin+"/git", []byte("#!/bin/sh\ncase \" $* \" in *' "+when+" '*) "+first+";; esac\nexec \""+real+"\" \"$@\"\n"), 0o700)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	return real
}

// 验过的是 A，按合并，最后从内容算的那一遍正在走，代码被改成 B（第五轮评审 G-F22）。
// 改在读到这个文件之前：读到的就是 B，只许拒绝、说代码变了。
func TestEditBeforeFinalReadIsRefused(t *testing.T) {
	j := r5Page(t)
	path := task.Config.Tree + "/code"
	r5Git(t, "update-index", "printf B > \""+path+"\"") // 读内容、登记索引的是这一步
	why := ask(t, j, "m.json", task.Message{Op: "merge", Args: []string{task.Num(j.Gate.Wait.ID)}})
	if b, _ := os.ReadFile(path); string(b) != "B" {
		t.Fatalf("没摆成要验的样子：该已经改成 B，读到 %q", b)
	}
	if j.Gate.Done || why == "" {
		t.Errorf("读到的已经是 B，合并收下了=%v，答复 %q：只许拒绝、说为什么", j.Gate.Done, why)
	}
}

// 改在读完以后：这个空子关不掉（看完以后总可以再改），所以认冻结的那一份。可以拒绝；收下也行，
// 但现状里要点名交付的是哪一份、看得见工作目录后来又变了；并且用普通的 git 从飞轮的私有引用取出来，内容真的是 A。
func TestEditAfterFinalReadDeliversTheFrozenOne(t *testing.T) {
	j := r5Page(t)
	path := task.Config.Tree + "/code"
	git := r5Git(t, "write-tree", "printf B > \""+path+"\"")
	why := ask(t, j, "m.json", task.Message{Op: "merge", Args: []string{task.Num(j.Gate.Wait.ID)}})
	if b, _ := os.ReadFile(path); string(b) != "B" {
		t.Fatalf("没摆成要验的样子：该已经改成 B，读到 %q", b)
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
	if !strings.Contains(said, "变") {
		t.Errorf("工作目录已经是 B，现状里没说后来又变了：%q", said)
	}
	out, err := exec.Command(git, "-C", task.Config.Tree, "for-each-ref", "--format=%(objectname) %(refname)", "refs/fw/").Output()
	task.Must(err)
	named := 0
	for line := range strings.Lines(string(out)) {
		id, ref, _ := strings.Cut(strings.TrimSpace(line), " ")
		if len(id) < 7 || !strings.Contains(said, id[:7]) {
			continue
		}
		named++
		if got, err := exec.Command(git, "-C", task.Config.Tree, "show", ref+":code").Output(); err != nil || string(got) != "A" {
			t.Errorf("现状点名交付的那一份，从 %s 取出来是 %q（%v），该是 A", ref, got, err)
		}
	}
	if named != 1 {
		t.Errorf("现状里点名的那一份，该正好对上一个私有引用，对上了 %d 个；引用：%q；现状：%q", named, out, said)
	}
}

// 平常那一眼可以晚一点看出来，不能永远看不出来：低频的内容核对到了，缓存看漏的改动要看出来，旧的交付页要撤掉。
func TestMissedEditIsFoundByContentRefresh(t *testing.T) {
	for what, c := range map[string]struct {
		next   string
		seen   bool // 改完马上看一眼就该看得出来
		leaves bool // 交付页最后该撤
	}{
		"缓存看漏的": {"B", false, true}, "一眼就看得出的（对照）": {"BB", true, true}, "内容没变（对照）": {"A", false, false},
	} {
		t.Run(what, func(t *testing.T) {
			j := r5Page(t)
			task.Config.Check = []string{"/usr/bin/true"} // 撤页以后会去查
			t.Cleanup(j.cancel)
			task.Must(json.Unmarshal([]byte(`{"ms":{"refresh":300,"poll":50}}`), &task.Config))
			path, old := task.Config.Tree+"/code", time.Unix(1700000000, 0)
			write := func(s string) {
				task.Must(os.WriteFile(path, []byte(s), 0o600))
				task.Must(os.Chtimes(path, old, old))
			}
			page, was := j.Gate.Wait.ID, j.view.Code
			for try := 0; ; try++ {
				if try == 20 {
					t.Fatal("没摆成要验的样子：试了 20 次总跨秒")
				}
				second := time.Now().Unix()
				write("A")
				j.snapshot()
				write(c.next)
				if time.Now().Unix() == second {
					break
				}
			}
			if seen := j.snapshot().Code != was; seen != c.seen && c.next != "B" {
				t.Fatalf("没摆成要验的样子：平常那一眼看出来了=%v，该是 %v", seen, c.seen)
			}
			still := func() bool { return j.Gate.Wait != nil && j.Gate.Wait.Kind == "deliver" && j.Gate.Wait.ID == page }
			for end := time.Now().Add(3 * time.Second); time.Now().Before(end) && (still() || !c.leaves); time.Sleep(20 * time.Millisecond) {
				j.tick()
			}
			if left := !still(); left != c.leaves {
				t.Errorf("核对间隔配成 0.3 秒，看了三秒：旧交付页撤了=%v，该是 %v", left, c.leaves)
			}
		})
	}
}
