//go:build fwtest

package task

import (
	"fmt"
	"os"
	"sync"
	"syscall"
)

// 避免竞态检测器退出前的一秒等待计入同步钩子的耗时。
const HookEnv = "GORACE=atexit_sleep_ms=0 "

var mu sync.Mutex
var counts = map[string]int64{}

func Point(name string) {
	mu.Lock()
	defer mu.Unlock()
	counts[""]++
	counts[name]++

	if f, e := os.OpenFile(Home+"/writes.log", os.O_WRONLY|os.O_APPEND, 0); e == nil {
		fmt.Fprintln(f, Role, os.Getpid(), name)
		f.Close()
	}
	var k struct {
		Role, Name, Who string
		N               int64
	}
	if Read(Home+"/kill.json", &k) && k.Role == Role && (k.Name == "" || k.Name == name) && k.N == counts[k.Name] {
		if f, e := os.OpenFile(Home+"/killed", os.O_CREATE|os.O_EXCL, 0600); e == nil {
			f.Close()
			if k.Who == "parent" { // 杀的是起它的那个，它自己接着走
				syscall.Kill(os.Getppid(), syscall.SIGKILL)
				return
			}
			syscall.Kill(os.Getpid(), syscall.SIGKILL)
		}
	}
}
