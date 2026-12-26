package task

import (
	"os"
	"os/exec"
	"sync"
	"testing"
)

// 几个进程、几条线同时头一次建同一个文件（锁、收件夹）：都要开得开。
// 在 macOS 27.0.1 上量过：通过打开的目录带着 O_CREATE 一起开同一个还没有的名字，八个里有将近一半得到“没有这个文件”；
// 四个进程一起也一样。照路径开（os.OpenFile）没有这回事。
func TestCreateTogether(t *testing.T) {
	if os.Getenv("FW_TEST_CREATE") == "" {
		// 另起一个从没接手过任务目录的进程：在这里直接改 root，别的测试的命令刚结束、旁听它的协程可能还在读
		c := exec.Command(os.Args[0], "-test.run=^TestCreateTogether$")
		c.Env = append(os.Environ(), "FW_TEST_CREATE=yes")
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%v：%s", err, out)
		}
		return
	}
	t.Setenv("FW_HOME", t.TempDir())
	Init("judge", "T1")
	Must(os.MkdirAll(Dir, 0o700))
	Attach()
	for what, create := range map[string]func(name string) error{
		"文件": func(name string) error {
			f, err := OpenFile(Dir+name, os.O_CREATE|os.O_RDWR, 0o600)
			if err == nil {
				f.Close()
			}
			return err
		},
		"追加的文件": func(name string) error {
			f, err := OpenFile(Dir+name, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
			if err == nil {
				f.Close()
			}
			return err
		},
		"目录": func(name string) error { return Try(func() { Mk(Dir + "d-" + name + "/in") }) },
	} {
		t.Run(what, func(t *testing.T) {
			bad, last := 0, error(nil)
			for n := range 300 {
				var all sync.WaitGroup
				var mu sync.Mutex
				start := make(chan bool)
				for range 8 {
					all.Go(func() {
						<-start
						if err := create(what + Num(n)); err != nil {
							mu.Lock()
							bad, last = bad+1, err
							mu.Unlock()
						}
					})
				}
				close(start)
				all.Wait()
			}
			if bad > 0 {
				t.Errorf("八个一起头一次建同一个，300 轮里 %d 次没成，最后一次：%v", bad, last)
			}
		})
	}
	// 真没有的目录里建不出来，照样要报错，不能一直试
	if _, err := OpenFile(Dir+"没有的目录/x", os.O_CREATE|os.O_RDWR, 0o600); !os.IsNotExist(err) {
		t.Errorf("上一层目录没有，该报没有，实际 %v", err)
	}
}
