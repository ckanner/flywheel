//go:build fwtest

package task

import (
	"fmt"
	"os"
	"sync/atomic"
	"syscall"
)

var count atomic.Int64

func Point(name string) {
	n := count.Add(1)
	if f, e := os.OpenFile(Home+"/writes.log", os.O_WRONLY|os.O_APPEND, 0); e == nil {
		fmt.Fprintln(f, Role, os.Getpid(), name)
		f.Close()
	}
	var k struct {
		Role string
		N    int64
	}
	if Read(Home+"/kill.json", &k) && k.Role == Role && k.N == n {
		if f, e := os.OpenFile(Home+"/killed", os.O_CREATE|os.O_EXCL, 0600); e == nil {
			f.Close()
			syscall.Kill(os.Getpid(), syscall.SIGKILL)
		}
	}
}
