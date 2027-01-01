package task

import (
	"cmp"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// 原则一其余：使用者自己的 git 设置和索引标志，不许让飞轮看漏改动；铺出来的副本要和候选一样（第五轮评审 C-F14、U07）。

func configRepo(t *testing.T) (run func(args ...string)) {
	t.Helper()
	Config.Tree, Dir = t.TempDir(), t.TempDir()+"/"
	run = func(args ...string) {
		t.Helper()
		c := exec.Command("git", append([]string{"-C", Config.Tree, "-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v：%v\n%s", args, err, out)
		}
	}
	run("init", "-q")
	Must(os.MkdirAll(Config.Tree+"/dir", 0o700))
	for name, text := range map[string]string{"code": "A", "dir/more": "甲", "plain": "不动"} {
		Must(os.WriteFile(Config.Tree+"/"+name, []byte(text), 0o600))
	}
	run("add", ".")
	run("commit", "-qm", "start")
	return run
}

func TestUserGitSettingsDoNotHideEdits(t *testing.T) {
	for what, set := range map[string][][]string{
		"什么都没设（对照）":                nil,
		"core.checkStat=minimal":   {{"config", "core.checkStat", "minimal"}},
		"core.trustctime=false":    {{"config", "core.trustctime", "false"}},
		"core.ignoreStat=true":     {{"config", "core.ignoreStat", "true"}, {"update-index", "--really-refresh"}},
		"core.untrackedCache=true": {{"config", "core.untrackedCache", "true"}, {"update-index", "--untracked-cache"}, {"status"}},
		"core.splitIndex=true":     {{"config", "core.splitIndex", "true"}, {"update-index", "--split-index"}},
		"core.filemode=false":      {{"config", "core.filemode", "false"}},
		"assume-unchanged":         {{"update-index", "--assume-unchanged", "code", "dir/more"}},
		"skip-worktree":            {{"update-index", "--skip-worktree", "code", "dir/more"}},
		"稀疏检出，稀疏的那几个又自己写回来了":        {{"sparse-checkout", "set", "--cone", "--sparse-index", "别处"}},
		"checkStat=minimal 加免检查的标志": {{"config", "core.checkStat", "minimal"}, {"update-index", "--assume-unchanged", "code", "dir/more"}},
	} {
		t.Run(what, func(t *testing.T) {
			run := configRepo(t)
			for _, args := range set {
				run(args...)
			}
			at := time.Unix(1700000000, 0)
			write := func(code, more string) {
				Must(os.MkdirAll(Config.Tree+"/dir", 0o700))
				for name, text := range map[string]string{"code": code, "dir/more": more} {
					Must(os.WriteFile(Config.Tree+"/"+name, []byte(text), 0o600))
					Must(os.Chtimes(Config.Tree+"/"+name, at, at))
				}
			}
			write("A", "甲")
			var cache Cache
			first := cache.Tree().Code
			// 离开写索引的那一秒：这里验的是设置，不是同一秒里改两次
			time.Sleep(time.Until(time.Now().Truncate(time.Second).Add(1100 * time.Millisecond)))
			write("B", "乙")
			second := cache.Tree().Code
			if second == first {
				t.Errorf("改了两个文件，接着看没看出来")
			}
			var fresh Cache
			if again := fresh.Tree().Code; again != second {
				t.Errorf("接着看的是 %s，从头看的是 %s", second, again)
			}
			Must(os.Chmod(Config.Tree+"/code", 0o700))
			if cache.Tree().Code == second {
				t.Error("加了可执行位，没看出来")
			}
			Must(os.WriteFile(Config.Tree+"/dir/new", []byte("新"), 0o600))
			third := cache.Tree()
			copied := t.TempDir() + "/copy"
			Must(third.Freeze(copied))
			for name, want := range map[string]string{"code": "B", "dir/more": "乙", "dir/new": "新", "plain": "不动"} {
				if b, _ := os.ReadFile(copied + "/" + name); string(b) != want {
					if name == "plain" && strings.HasPrefix(what, "稀疏") { // 没铺出来的不算在内，和工作目录一样
						if _, err := os.Stat(Config.Tree + "/plain"); os.IsNotExist(err) {
							continue
						}
					}
					t.Errorf("副本里 %s 是 %q，该是 %q", name, b, want)
				}
			}
		})
	}
}

// 仓库自己配了内容过滤器，脚本写的是仓库里的相对路径。铺副本时换了目录，脚本叫不起来，git 照样退 0：
// 检查就会在内容不对的副本里跑。要么铺得和工作目录一样，要么说铺不出来，不许不吭声。
// 存进去的那一步认得已经封好的内容，再封一遍还是它（git-lfs 的指针也是这样）：拿副本再过一遍过滤器去比，比不出铺坏了。
func TestFrozenCopyIsWhatWasSeen(t *testing.T) {
	for _, c := range []struct {
		what, smudge string
		copies       bool // 该铺得出来
	}{
		{"脚本是绝对路径（对照）", "TREE/unseal", true},
		{"脚本是仓库里的相对路径", "./unseal", false},
		{"脚本每次都失败", "false", false},
	} {
		t.Run(c.what, func(t *testing.T) {
			run := configRepo(t)
			for name, script := range map[string]string{"seal": `sed 's/^\(SEAL:\)*/SEAL:/'`, "unseal": "sed s/^SEAL://"} {
				Must(os.WriteFile(Config.Tree+"/"+name, []byte("#!/bin/sh\nexec "+script+"\n"), 0o700))
			}
			Must(os.WriteFile(Config.Tree+"/.gitattributes", []byte("*.dat filter=seal\n"), 0o600))
			run("config", "filter.seal.clean", Config.Tree+"/seal")
			run("config", "filter.seal.smudge", strings.Replace(c.smudge, "TREE", Config.Tree, 1))
			Must(os.WriteFile(Config.Tree+"/a.dat", []byte("明文\n"), 0o600))
			var cache Cache
			snap, copied := cache.Tree(), t.TempDir()+"/copy"
			var said error
			err := Try(func() { said = snap.Freeze(copied) })
			err = cmp.Or(err, said) // 办不成是返回来还是往外抛，都算说了
			b, _ := os.ReadFile(copied + "/a.dat")
			if c.copies && err != nil {
				t.Fatalf("没摆成：对照的那一格该铺得出来：%v", err)
			}
			if err == nil && string(b) != "明文\n" {
				t.Errorf("工作目录里是明文，副本里是 %q，却没说铺坏了", b)
			}
			if err != nil && !strings.Contains(err.Error(), "a.dat") {
				t.Errorf("说了铺不出来，没说是哪个文件：%v", err)
			}
		})
	}
}

// 平常那一眼照旧走缓存：没动过的文件，内容一次也不许再读；改了哪个读哪个。数的是仓库自己的过滤器读了几回，不看用了几秒。
func TestPlainLookReadsOnlyWhatChanged(t *testing.T) {
	tree, log := t.TempDir(), t.TempDir()+"/reads"
	Config.Tree, Dir = tree, t.TempDir()+"/"
	Must(exec.Command("git", "init", "-q", tree).Run())
	Must(exec.Command("git", "-C", tree, "config", "filter.count.clean", "echo %f >> '"+log+"'; cat").Run())
	Must(os.MkdirAll(tree+"/.git/info", 0o700))
	Must(os.WriteFile(tree+"/.git/info/attributes", []byte("* filter=count\n"), 0o600))
	put := func(name, text string, at time.Time) {
		Must(os.WriteFile(tree+"/"+name, []byte(text), 0o600))
		Must(os.Chtimes(tree+"/"+name, at, at))
	}
	old := time.Unix(1700000000, 0)
	for i := range 40 {
		put(Num(i), "内容 "+Num(i), old)
	}
	reads := func() int { b, _ := os.ReadFile(log); return strings.Count(string(b), "\n") }
	var cache Cache
	first := cache.Tree()
	if reads() < 40 {
		t.Fatalf("没摆成（不算程序不对）：头一眼该把四十个文件都读一遍，过滤器只数到 %d", reads())
	}
	was := reads()
	for range 3 {
		if cache.Tree() != first {
			t.Fatal("什么都没动，指纹变了")
		}
	}
	if n := reads() - was; n != 0 {
		t.Errorf("四十个文件一个没动，平常又看三眼，读了 %d 回内容", n)
	}
	was = reads()
	put("7", "改过了", old.Add(time.Hour))
	if now := cache.Tree(); now == first || reads()-was < 1 || reads()-was > 2 {
		t.Errorf("只改了一个文件，读了 %d 回内容，指纹变了=%v", reads()-was, now != first)
	}
}
