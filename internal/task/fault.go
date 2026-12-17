//go:build fwtest

package task

import (
	"fmt"
	"os"
	"sync"
	"syscall"
)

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
		Role, Name string
		N          int64
	}
	if Read(Home+"/kill.json", &k) && k.Role == Role && (k.Name == "" || k.Name == name) && k.N == counts[k.Name] {
		if f, e := os.OpenFile(Home+"/killed", os.O_CREATE|os.O_EXCL, 0600); e == nil {
			f.Close()
			syscall.Kill(os.Getpid(), syscall.SIGKILL)
		}
	}
}
