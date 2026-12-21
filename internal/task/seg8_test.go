package task

import (
	"fmt"
	"os"
	"testing"
	"time"
)

// 等一份答复的人隔一会儿看一眼，文件就在两眼之间冒出来：那是“刚到”，不是“读不出”。
// 以前打开时还没有、再核对时已经有了，就报“无法读取”，等答复的钩子和命令跟着失败。
func TestReadWhileFileAppears(t *testing.T) {
	dir := t.TempDir() + "/"
	tried := 0
	for end := time.Now().Add(1500 * time.Millisecond); time.Now().Before(end); tried++ {
		path := fmt.Sprint(dir, tried, ".json")
		Must(os.WriteFile(path+".tmp", []byte(`"到了"`), 0o600))
		go os.Rename(path+".tmp", path)
		var got string
		for {
			var ok bool
			if err := Try(func() { ok = Read(path, &got) }); err != nil {
				t.Fatalf("第 %d 份刚到就读，说成了读不出：%v", tried+1, err)
			}
			if ok {
				break
			}
		}
		if got != "到了" {
			t.Fatalf("读到的是 %q", got)
		}
	}
	// 断了的链接一直读不出：不能当成“没有”。
	Must(os.Symlink(dir+"没有的", dir+"断的"))
	if err := Try(func() { var v any; Read(dir+"断的", &v) }); err == nil {
		t.Error("断了的链接被当成没有这份文件")
	}
	t.Logf("试了 %d 份", tried)
}

// 列目录也一样：目录整个刚改名到位，要么还没有，要么列得全，不能说读不出。
func TestListWhileDirectoryAppears(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	Init("ctl", "T1")
	Mk(Dir)
	for i, end := 0, time.Now().Add(1500*time.Millisecond); time.Now().Before(end); i++ {
		name := fmt.Sprint("d", i)
		Must(os.Mkdir(Dir+name+".new", 0o700))
		Must(os.WriteFile(Dir+name+".new/a.json", []byte("1"), 0o600))
		go os.Rename(Dir+name+".new", Dir+name)
		for {
			names, err := List(name)
			if err != nil {
				t.Fatalf("第 %d 个目录刚到就列，说成了读不出：%v", i+1, err)
			}
			if len(names) == 1 {
				break
			}
		}
	}
	Must(os.Symlink(Dir+"没有的", Dir+"断的"))
	if _, err := List("断的"); err == nil {
		t.Error("断了的链接被当成没有这个目录")
	}
}
