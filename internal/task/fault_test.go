//go:build fwtest

package task

import (
	"bytes"
	"os"
	"os/exec"
	"syscall"
	"testing"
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
