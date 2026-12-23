package task

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// failure 是写的时候出的错，飞轮自己是直接 panic 的。
func failure(f func()) (err any) {
	defer func() { err = recover() }()
	f()
	return nil
}

// AG07 写到一半失败（盘满、超限）、改名失败，都不留临时文件，原来那份不动。
func TestFailedWriteLeavesNoTempFile(t *testing.T) {
	dir := os.Getenv("FW_TEST_WRITE_FAIL")
	if dir == "" {
		dir = t.TempDir()
		if err := os.Mkdir(dir+"/占着", 0o700); err != nil {
			t.Fatal(err)
		}
		os.WriteFile(dir+"/占着/x", nil, 0o600)
		os.WriteFile(dir+"/原来的.json", []byte("原来的"), 0o600)
		c := exec.Command(os.Args[0], "-test.run=^TestFailedWriteLeavesNoTempFile$")
		c.Env = append(os.Environ(), "FW_TEST_WRITE_FAIL="+dir)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%v：%s", err, out)
		}
		return
	}
	signal.Ignore(unix.SIGXFSZ)
	left := func(when string) {
		t.Helper()
		names, err := filepath.Glob(dir + "/*.tmp")
		if err != nil || len(names) != 0 {
			t.Errorf("%s，留下了临时文件：%v %v", when, names, err)
		}
	}
	if err := failure(func() { Put(dir+"/占着", []byte("新的"), 0o600) }); err == nil {
		t.Error("没摆成：那个位置是装着东西的目录，改名却成了")
	}
	left("改名失败")
	var was unix.Rlimit
	if err := unix.Getrlimit(unix.RLIMIT_FSIZE, &was); err != nil {
		t.Fatal(err)
	}
	small := was
	small.Cur = 2
	if err := unix.Setrlimit(unix.RLIMIT_FSIZE, &small); err != nil {
		t.Fatal(err)
	}
	err := failure(func() { Put(dir+"/原来的.json", []byte("新的，写不完"), 0o600) })
	if e := unix.Setrlimit(unix.RLIMIT_FSIZE, &was); e != nil {
		t.Fatal(e)
	}
	if err == nil || !strings.Contains(fmt.Sprint(err), "file too large") {
		t.Errorf("没摆成：文件大小有上限，写还是成了：%v", err)
	}
	left("写到一半失败")
	if b, _ := os.ReadFile(dir + "/原来的.json"); string(b) != "原来的" {
		t.Errorf("没写成，原来那份却变了：%q", b)
	}
}
