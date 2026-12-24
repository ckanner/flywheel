package task

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 真仓库里常见、容易看漏或者看错的几种。每一步改动，指纹都该变；改回去，都该变回来；
// 副本要和当时的工作树一模一样，不多不少。
func TestTreeOddities(t *testing.T) {
	tree := t.TempDir()
	Config.Tree, Dir = tree, t.TempDir()+"/"
	run := func(dir string, args ...string) string {
		t.Helper()
		c := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "protocol.file.allow=always"}, args...)...)
		c.Dir = dir
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	put := func(name, text string) {
		t.Helper()
		Must(os.MkdirAll(filepath.Dir(filepath.Join(tree, name)), 0o700))
		Must(os.WriteFile(filepath.Join(tree, name), []byte(text), 0o600))
	}
	run(tree, "init", "-q")
	put("a.txt", "一")
	put(".gitignore", "node_modules/\n*.log\n")
	run(tree, "add", ".")
	run(tree, "commit", "-qm", "start")
	var cache Cache
	see := func() string { t.Helper(); return cache.Tree().Code }
	last := see()
	if see() != last {
		t.Fatal("什么都没改，指纹变了")
	}
	changed := func(what string, f func()) {
		t.Helper()
		f()
		now := see()
		if now == last {
			t.Fatalf("%s：没看出来", what)
		}
		// 从头看的那一份会清掉留下的旧索引：先把接着看的这一份挪开，看完再放回去，不然后面每一步都成了从头看。
		aside := t.TempDir() + "/index"
		Must(os.Rename(cache.index, aside))
		var fresh Cache
		again := fresh.Tree().Code
		Must(os.Rename(aside, cache.index))
		if again != now {
			t.Fatalf("%s：接着看的是 %s，从头看的是 %s", what, now, again)
		}
		last = now
	}
	same := func(what string, f func()) {
		t.Helper()
		f()
		if see() != last {
			t.Fatalf("%s：不该算改了代码", what)
		}
	}
	old := last
	changed("同样长短、改回原来的时间", func() {
		st, _ := os.Stat(tree + "/a.txt")
		put("a.txt", "二")
		Must(os.Chtimes(tree+"/a.txt", st.ModTime(), st.ModTime()))
	})
	changed("原样改回去", func() { put("a.txt", "一") })
	if last != old {
		t.Fatal("内容改回去了，指纹没回去")
	}
	changed("加了可执行位", func() { Must(os.Chmod(tree+"/a.txt", 0o700)) })
	changed("没进版本库的新文件", func() { put("新 文件\n换行.txt", "x") })
	changed("新文件又改了", func() { put("新 文件\n换行.txt", "y") })
	changed("新文件删了", func() { Must(os.Remove(tree + "/新 文件\n换行.txt")) })
	changed("删了版本库里的", func() { Must(os.Remove(tree + "/a.txt")) })
	changed("文件变成目录", func() { put("a.txt/b", "z") })
	changed("软链接", func() { Must(os.Symlink("a.txt/b", tree+"/link")) })
	changed("暂存了一半", func() { put("c.txt", "暂存的"); run(tree, "add", "c.txt"); put("c.txt", "没暂存的") })
	same("被忽略的", func() { put("node_modules/x/index.js", "1"); put("out.log", "1") })
	same("飞轮自己的文件夹", func() { put(".fw/done/1.json", "{}") })
	same("只是暂存了一下", func() { run(tree, "add", "c.txt") })
	same("提交了一下", func() { run(tree, "add", "-A"); run(tree, "commit", "-qm", "mid") })
	// 工作树里套着另一个仓库：看不进去没关系，不能因此整个卡住
	nested := tree + "/nested"
	Must(os.MkdirAll(nested, 0o700))
	run(nested, "init", "-q")
	Must(os.WriteFile(nested+"/f", []byte("1"), 0o600))
	run(nested, "add", ".")
	run(nested, "commit", "-qm", "in")
	last = see()
	index, head := run(tree, "diff", "--cached", "--name-only"), run(tree, "rev-parse", "HEAD")
	copyDir := t.TempDir() + "/copy"
	snap := cache.Tree()
	put("c.txt", "冻结以后才改的")
	Must(snap.Freeze(copyDir))
	for name, want := range map[string]string{"c.txt": "没暂存的", "a.txt/b": "z", "link": "z"} {
		if b, _ := os.ReadFile(filepath.Join(copyDir, name)); string(b) != want {
			t.Errorf("副本里 %s 是 %q，该是 %q", name, b, want)
		}
	}
	for _, name := range []string{"node_modules", "out.log", ".fw/done", ".fw/index"} {
		if _, err := os.Lstat(filepath.Join(copyDir, name)); err == nil {
			t.Errorf("副本里不该有 %s", name)
		}
	}
	if a, b := run(tree, "diff", "--cached", "--name-only"), run(tree, "rev-parse", "HEAD"); a != index || b != head {
		t.Error("动了用户的暂存区或者提交")
	}
}

// 五千个文件的仓库，第二次看不能再把内容读一遍。
func TestTreeLarge(t *testing.T) {
	tree := t.TempDir()
	Config.Tree, Dir = tree, t.TempDir()+"/"
	Must(exec.Command("git", "init", "-q", tree).Run())
	for i := range 5000 {
		dir := tree + "/d" + Num(i%50)
		os.MkdirAll(dir, 0o700)
		Must(os.WriteFile(dir+"/"+Num(i), []byte(strings.Repeat(Num(i), 100)), 0o600))
	}
	var cache Cache
	start := time.Now()
	snap := cache.Tree()
	first := time.Since(start)
	start = time.Now()
	cache.Tree()
	second := time.Since(start)
	start = time.Now()
	Must(snap.Freeze(t.TempDir() + "/copy"))
	t.Logf("5000 个文件：头一次 %v，再看一次 %v，铺副本 %v", first, second, time.Since(start))
	if second > 2*time.Second {
		t.Errorf("再看一次要 %v", second)
	}
}
