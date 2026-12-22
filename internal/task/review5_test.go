package task

import (
	"os/exec"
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
