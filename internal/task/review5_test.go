package task

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
)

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

// 写之前核对过一遍，写临时文件的工夫里换了人：换上去之前还要再核对一遍，不能盖掉别人的，临时文件也不留。
func TestSaveIfChecksAgainBeforeReplacing(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/x.json"
	Put(path, []byte(`"别人的"`), 0o600)
	asked := 0
	if SaveIf(path, "我的", func() bool { asked++; return asked == 1 }) {
		t.Error("换上去之前归属已经变了，还说写成了")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != `"别人的"` {
		t.Errorf("别人的那一份成了 %s（%v）", b, err)
	}
	if all, err := os.ReadDir(dir); err != nil || len(all) != 1 {
		t.Errorf("留下了别的文件：%v（%v）", all, err)
	}
}

// 任务目录里的子目录被换成指到别处的链接：不支持，见 docs/files.md。碰上的时候要点名是哪一个、说是链接、说不支持，
// 不能只有一句系统的英文；也不能顺着链接往外写（第五轮分段评审 S08）。
func TestLinkedSubdirIsNamed(t *testing.T) {
	for what, c := range map[string]struct{ link, dir string }{
		"要建的在链接下面": {"rounds", "rounds/1/check/out"}, "要用的就是链接": {"jobs", "jobs"},
	} {
		t.Run(what, func(t *testing.T) {
			t.Setenv("FW_HOME", t.TempDir())
			Init("judge", "T1")
			Mk(Dir)
			away := t.TempDir()
			Must(os.Symlink(away, Dir+c.link))
			Attach()
			t.Cleanup(func() { root.Close(); root = nil })
			said := func() (said string) {
				defer func() { // 崩出来的话也是给人看的，照样要说清
					if e := recover(); e != nil {
						said = fmt.Sprint(e)
					}
				}()
				Mk(Dir + c.dir)
				Put(Dir+c.dir+"/x.json", []byte("1"), 0o600)
				return ""
			}()
			if !strings.Contains(said, c.link) || !strings.Contains(said, "链接") || !strings.Contains(said, "不支持") {
				t.Errorf("%s/ 是指到别处的链接：该点名、说不支持，实际说的是 %q", c.link, said)
			}
			if out, _ := os.ReadDir(away); len(out) != 0 {
				t.Errorf("顺着链接写到外面去了：%v", out)
			}
		})
	}
}
