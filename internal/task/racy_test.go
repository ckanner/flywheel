package task

import (
	"os"
	"os/exec"
	"testing"
	"time"
)

// 改得一样长、和上一次看是在同一秒、索引又正好在下一秒才落盘：git 只比大小和整秒的时间，会认为没改过，
// 而且以后每一眼都认为没改过。飞轮就会一直拿着旧版本的指纹，查的、放行的都不是现在的代码。
// 2026-12-21 忙着改代码的那组测试碰上过一次。这里把时机钉死：快照做到最后一步时文件变了，拖到下一秒才写完索引。
func TestSameSecondEditIsNotMissedForever(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	Init("judge", "T1")
	Mk(Dir)
	Config.Tree = t.TempDir()
	Must(exec.Command("git", "init", "-q", Config.Tree).Run())
	real, err := exec.LookPath("git")
	Must(err)
	bin, code := t.TempDir(), Config.Tree+"/code"
	// 真的做完最后一步，文件才变；索引的时间落在下一秒
	Must(os.WriteFile(bin+"/git", []byte(`#!/bin/sh
"`+real+`" "$@" || exit
case " $* " in *" write-tree "*)
  if test -e "`+bin+`/edit"; then
    rm "`+bin+`/edit"
    printf 'two' > "`+code+`"
    s=$(date +%s); while test "$(date +%s)" = "$s"; do sleep 0.02; done
    touch "$GIT_INDEX_FILE"
  fi ;;
esac
`), 0o700))
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	var cache Cache
	Must(os.WriteFile(code, []byte("zero"), 0o600))
	cache.Tree()
	for try := 0; ; try++ {
		for time.Now().Nanosecond() > 2e8 { // 一秒刚开头才动手，留够在同一秒里再改一次
			time.Sleep(5 * time.Millisecond)
		}
		Must(os.WriteFile(code, []byte("one"), 0o600))
		first, err := os.Stat(code)
		Must(err)
		Must(os.WriteFile(bin+"/edit", nil, 0o600))
		old := cache.Tree()
		second, err := os.Stat(code)
		Must(err)
		if first.ModTime().Unix() != second.ModTime().Unix() || first.Size() != second.Size() {
			if try == 5 {
				t.Fatal("机器太忙，摆不成同一秒里改两次")
			}
			continue
		}
		for range 3 {
			if cache.Tree() != old {
				return
			}
		}
		t.Fatalf("文件早就变了，看了三眼还说是旧版本 %s", old.Code)
	}
}
