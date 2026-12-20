//go:build fwtest

package task

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

// 在子进程里放几个同名落点，确认中间的其他动作不会提前触发。
func TestNamedKill(t *testing.T) {
	if os.Getenv("FW_POINT_HELPER") == "yes" {
		Init("judge", "T1")
		Point("write")
		Point("knock")
		Point("knock-open")
		Point("release")
		Point("knock")
		return
	}
	for _, tc := range []struct {
		name     string
		n, lines int
		after    string
	}{{"knock", 2, 5, ""}, {"release", 1, 4, ""}, {"", 3, 3, ""}, {"", 1, 4, "knock-open"}, {"", 3, 4, "write"}} {
		home := t.TempDir()
		path := home + "/writes.log"
		Must(os.WriteFile(path, nil, 0600))
		Must(os.WriteFile(home+"/kill.json", JSON(map[string]any{"role": "judge", "name": tc.name, "n": tc.n, "after": tc.after}), 0600))
		c := exec.Command(os.Args[0], "-test.run=^TestNamedKill$")
		c.Env = append(os.Environ(), "FW_HOME="+home, "FW_POINT_HELPER=yes")
		err := c.Run()
		if err == nil || c.ProcessState == nil || c.ProcessState.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
			t.Fatal(tc, err)
		}
		b, err := os.ReadFile(path)
		Must(err)
		if bytes.Count(b, []byte("\n")) != tc.lines {
			t.Fatalf("%+v\n%s", tc, b)
		}
	}
}

// 正要记“杀的是谁”的时候，别人也可能来杀它：客户端退了，看守清空整个进程组，等着的钩子就在里面。
// 那张记录要么没有，要么是完整的，不能留一张空的。
func TestKillRecordIsWhole(t *testing.T) {
	run := func(kill bool) (whole bool) {
		t.Helper()
		home := t.TempDir()
		path := home + "/killed"
		Must(os.WriteFile(home+"/writes.log", nil, 0600))
		Must(os.WriteFile(home+"/kill.json", JSON(map[string]any{"role": "judge", "name": "knock", "n": 1}), 0600))
		c := exec.Command(os.Args[0], "-test.run=^TestNamedKill$")
		c.Env = append(os.Environ(), "FW_HOME="+home, "FW_POINT_HELPER=yes")
		Must(c.Start())
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); {
			if list, _ := os.ReadDir(home); !kill || len(list) > 3 { // writes.log、kill.json、instances.log 以外又多了一个：它正在记
				break
			}
		}
		if kill {
			c.Process.Kill()
		}
		c.Wait()
		b, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			return false
		}
		Must(err)
		var k struct {
			Pid  int
			Born int64
		}
		if json.Unmarshal(b, &k) != nil || k.Pid != c.Process.Pid || k.Born == 0 {
			t.Fatalf("留下一张不完整的记录：%q", b)
		}
		return true
	}
	for range 5 { // 没人从外面杀它：记录一定要挂得上、读得回来
		if !run(false) {
			t.Fatal("没人打扰，也没留下记录")
		}
	}
	seen := 0
	for range 200 {
		if run(true) {
			seen++
		}
	}
	t.Logf("杀了 200 次，%d 次留下了记录，都完整", seen)
}
