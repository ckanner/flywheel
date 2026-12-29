//go:build fwtest

package task

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"slices"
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

// 停下的钩子碰巧落没落在两眼之间，头一轮就走没走到“收件”那一处。要杀后面那一轮的，头一轮走到过没有都得杀在后面；
// 只要头一轮的，头一轮没走到，就一次也不杀。
func TestAimCountsOnlyInItsRound(t *testing.T) {
	const spot = "rename<judge.go:1<hook.stop"
	between, plain := []string{"write<a.go:1<hook.stop", spot}, []string{"write<a.go:1<hook.stop"}
	review := []string{"write<b.go:1<review.result", "write<c.go:1<hook.start"}
	for _, c := range []struct {
		name         string
		first        []string // 头一轮走的
		since, until string
		want         int // 杀在第几个上，从 1 数；0 是不杀
	}{
		{"要后面那一轮，头一轮也走到过", between, "review.result", "", 6},
		{"要后面那一轮，头一轮没走到", plain, "review.result", "", 5},
		{"要头一轮，走到了", between, "", "review.result", 2},
		{"要头一轮，没走到", plain, "", "review.result", 0},
		{"没说要哪一轮，头一个就算", between, "", "", 2},
		{"同一行在前一件事上走过", []string{"rename<judge.go:1<exited", "write<a.go:1<hook.stop", spot}, "", "", 3},
	} {
		for _, loose := range []bool{true, false} {
			passed, steps, inside, over, begun, ended = 0, 0, false, false, false, false
			a := aim{Place: spot, N: 1, Loose: loose, Since: c.since, Until: c.until}
			if !loose {
				a.Anchor, a.Times = "write<a.go:1<hook.stop", 1
			}
			got := 0
			for i, at := range slices.Concat(c.first, review, between) {
				if a.hit("rename", at) {
					got = i + 1
					break
				}
			}
			if got != c.want {
				t.Errorf("%s（不看路标 %v）：该杀在第 %d 个，杀在了第 %d 个", c.name, loose, c.want, got)
			}
		}
	}
	// 同一处探听回信在重启记录前后都出现过。两种瞄法都只能取后者。
	for _, loose := range []bool{true, false} {
		passed, steps, inside, over, begun, ended = 0, 0, false, false, false, false
		a := aim{Place: "mkdir<probe.go:1<restart", N: 1, Loose: loose}
		if a.hit("mkdir", "mkdir<probe.go:1<") || !a.hit("mkdir", a.Place) {
			t.Errorf("探听回答没有区分重启前后（不看路标 %v）", loose)
		}
	}
	passed, steps, inside, over, begun, ended = 0, 0, false, false, false, false
}
