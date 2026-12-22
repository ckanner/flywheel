package task

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// 同一秒里写 A、把修改时间拨回一个旧时间、看一眼，再原地写一样长的 B、拨回同一个旧时间：
// 之后每一眼都该是 B 的指纹。复制、同步、生成器都会这样恢复时间。（第五轮评审 G-F12）
func TestSameSecondRewriteWithOldMtimeIsSeen(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	Init("judge", "T3")
	old := time.Unix(1700000000, 0)
	for try := 0; try < 20; try++ {
		dir := t.TempDir()
		Config.Tree = dir
		Must(exec.Command("git", "init", "-q", dir).Run())
		path := dir + "/code"
		write := func(s string) { Must(os.WriteFile(path, []byte(s), 0o600)); Must(os.Chtimes(path, old, old)) }
		// 不靠睡等整秒：前后各看一次钟，跨了秒就换个目录重来
		second := time.Now().Unix()
		write("A")
		var cache Cache
		a := cache.Tree()
		write("B")
		if time.Now().Unix() != second {
			continue
		}
		b, again := cache.Tree(), cache.Tree()
		// 对照用仓库自己的索引从磁盘上的 B 建树，不经过被测的缓存
		if got, err := os.ReadFile(path); err != nil || string(got) != "B" {
			t.Fatalf("没摆成要验的样子：文件该是 B，读到 %q（%v）", got, err)
		}
		Must(exec.Command("git", "-C", dir, "-c", "core.hooksPath=/dev/null", "add", "--", "code").Run())
		out, err := exec.Command("git", "-C", dir, "write-tree").Output()
		Must(err)
		want := strings.TrimSpace(string(out))
		if a.Code == want {
			t.Fatal("没摆成要验的样子：A 和 B 建出来的树一样")
		}
		if b.Code != want || again.Code != want {
			t.Fatalf("同一秒里 A 改成一样长的 B、修改时间拨回原样：之后两眼该是 B 的 %s，实际 %s、%s（A 是 %s）", want, b.Code, again.Code, a.Code)
		}
		return
	}
	t.Fatal("没摆成要验的样子：试了 20 次，写 A 到写完 B 总跨秒")
}

// 测试对应表里同一个键写了两遍、对着不同的用例：后一个盖掉前一个，少对了一条谁也不知道。要说出来，不能照旧算指纹。
func TestDuplicateCaseKeysAreRefused(t *testing.T) {
	for what, c := range map[string]struct {
		table string
		ok    bool
	}{
		"写了两遍": {`{"登录要密码":"TestLogin","登录要密码":"TestOther"}`, false}, "各写一遍（对照）": {`{"登录要密码":"TestLogin","能退出":"TestOther"}`, true},
	} {
		t.Run(what, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("FW_HOME", t.TempDir())
			Init("judge", "T1")
			Mk(Dir)
			Config.Tree = dir
			Must(exec.Command("git", "init", "-q", dir).Run())
			Put(dir+"/code", []byte("A"), 0o600)
			Put(dir+"/.fw/cases.json", []byte(c.table), 0o600)
			var cache Cache
			var got Snapshot
			err := Try(func() { got = cache.Tree() })
			if (err == nil) != c.ok {
				t.Errorf("对应表 %s：收下了=%v，该是 %v；表成了 %q（%v）", c.table, err == nil, c.ok, got.Table, err)
			}
		})
	}
}
