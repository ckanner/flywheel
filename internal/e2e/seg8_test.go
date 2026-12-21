package e2e

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// 第 8 段：在不在，问它、看它答不答；能不能办事是另一回事。父的没了，裁判正等着什么也要马上知道。

// s8SlowGit 换一版 fw，git 走场地里的 s4-git；写了 hang 这个文件它就挂住三十秒。
func (l *lab) s8SlowGit() (hang string) {
	l.Helper()
	git, err := exec.LookPath("git")
	l.ok(err)
	l.r4Use(r4OverlayFw(l.T, "s4-git", "../task/tree.go", `gitWait, "git", append(`, `gitWait, Home+"/s4-git", append(`))
	hang = l.home + "/s4-git-hang"
	l.ok(os.MkdirAll(l.home, 0o700))
	l.ok(os.WriteFile(l.home+"/s4-git", []byte("#!/bin/sh\nif test -e "+hang+"; then echo $$ > "+hang+".seen; exec sleep 30; fi\nexec "+git+" \"$@\"\n"), 0o700))
	return hang
}

func (l *lab) s8Hung(hang string) (pid int, wasBorn int64) {
	l.Helper()
	l.write(hang, "")
	l.poll("裁判卡在 git 上", func() bool {
		pid, _ = strconv.Atoi(strings.TrimSpace(read(hang + ".seen")))
		return pid != 0 && born(pid) != 0
	})
	return pid, born(pid)
}

// 裁判正等一条很慢的 git：find 等不到它能办事，就说它在等 git、退出非 0；只是问一问，不把 git 打断，也不算故障。
// 这期间现状仍是在场的裁判写的，不能说它不在。
func TestFindDoesNotCancelGit(t *testing.T) {
	s3Doors(t, func(t *testing.T, l *lab) {
		hang := l.s8SlowGit()
		l.spec["ms"].(map[string]int)["ready"] = 4000 // 太短的话，机器忙时连 open 都等不到就绪
		l.r4Idle()
		pid, wasBorn := l.s8Hung(hang)
		events := strings.Count(read(l.home+"/tasks/"+l.task+"/events.jsonl"), "\n")
		code, out, took := l.r4Timed("find")
		if code == 0 || !strings.Contains(out, "git") || took < 3*time.Second || took > 9*time.Second {
			l.fail("裁判卡在 git 上，find %s 后退出 %d，说的是：%s", took, code, out)
		}
		if born(pid) != wasBorn {
			l.fail("find 只是来问一问，却把正在跑的 git 打断了")
		}
		if n := strings.Count(read(l.home+"/tasks/"+l.task+"/events.jsonl"), "\n"); n != events {
			l.fail("问一问也记进了流水：%d 条变成 %d 条", events, n)
		}
		if f := l.s3Failure(); f.Count != 0 {
			l.fail("问一问算成了故障：%+v", f)
		}
		if _, all := l.ctl("state"); !strings.Contains(all, `"snapshot":false`) && !strings.Contains(all, `"snapshot": false`) {
			l.fail("裁判在场、只是在等 git，现状却说它不在：%s", all)
		}
		if born(pid) != wasBorn {
			l.fail("看一眼现状，把正在跑的 git 打断了")
		}
		if code, out, took := l.r4Timed("pause"); code != 0 || took > 4*time.Second {
			l.fail("问过以后按暂停：%s 后退出 %d，%s", took, code, out)
		}
		l.ok(os.Remove(hang))
		l.must("stop")
		l.poll("都退了", l.noRun)
		l.settled()
	})
}

// 裁判正等着 git，父的没了：不等 git 跑完，马上放手；find 一叫就有新的接上。
func TestOrphanDuringGit(t *testing.T) {
	s3Doors(t, func(t *testing.T, l *lab) {
		hang := l.s8SlowGit()
		l.r4Idle()
		l.s8Hung(hang)
		parent, judge := l.runs()
		jb := born(judge)
		l.kill(parent, born(parent))
		for end := time.Now().Add(4 * time.Second); born(judge) == jb; time.Sleep(20 * time.Millisecond) {
			if time.Now().After(end) {
				l.fail("父的没了四秒，裁判还卡在 git 上，拿着锁不放")
			}
		}
		l.ok(os.Remove(hang))
		l.must("find")
		if p, j := l.runs(); p == 0 || j == 0 {
			l.fail("find 退出 0，父 %d、裁判 %d", p, j)
		}
		l.settled()
	})
}

// 裁判起来了、收件也接过去了，可开格的那把锁还被人拿着，认领不了：find 不能提前说好了。
func TestFindWaitsForClaim(t *testing.T) {
	s3Doors(t, func(t *testing.T, l *lab) {
		l.r4Idle()
		release := l.flock(l.home + "/tasks/" + l.task + "/host.lock")
		l.s3KillJudge()
		l.poll("新的裁判起来了", func() bool { _, j := l.runs(); return j != 0 })
		freed := make(chan time.Time, 1)
		time.AfterFunc(2*time.Second, func() { freed <- time.Now(); release() })
		code, out, _ := l.r4Timed("find")
		done := time.Now()
		if code != 0 {
			l.fail("放开锁以后 find 还是没成：%d %s", code, out)
		}
		select {
		case at := <-freed:
			if done.Before(at) {
				l.fail("锁还没放开，find 就说好了")
			}
		default:
			l.fail("锁还没放开、裁判还没认领，find 就说好了")
		}
		l.settled()
	})
}

// 旧裁判收尾要七秒，比 ms.run（5 秒）还长。Rex 恢复的那一格里新起的 fw run 要等到它放手、接上，不用人去叫。
func TestRestoredPaneWaitsPastRunDeadline(t *testing.T) {
	t.Parallel()
	if host() != "rex" {
		t.Skip("没有窗格，没跑")
	}
	r4Doors2(t, func(t *testing.T, l *lab) {
		l.r4Use(r4OverlayFw(t, "s8-slow-close", "../../cmd/fw/judge.go", "	defer status.Leaving()\n",
			"	defer func() { status.Leaving(); if _, e := os.Stat(task.Home + \"/slow-close\"); e == nil { time.Sleep(7 * time.Second) } }()\n"))
		l.r4Idle()
		l.write(l.home+"/slow-close", "")
		parent, judge := l.runs()
		jb := born(judge)
		l.kill(parent, born(parent))
		l.rex("window", "new", "恢复的", "-s", l.blocks()[0].Session, "--keep-open", "--shell=none", "--focus=false",
			"--env", "FW_HOME="+l.home, "--env", "REX_SERVER="+l.socket(), "--env", "FW_HOST=rex", "--json", "--", l.fw, "run", l.task)
		start := time.Now()
		for end := start.Add(20 * time.Second); ; time.Sleep(100 * time.Millisecond) {
			if p, j := l.runs(); j != 0 && j != judge && p != parent {
				break
			}
			if time.Now().After(end) {
				l.fail("旧裁判收尾慢，恢复的那一格没等到它放手就走了，之后没人接手")
			}
		}
		if born(judge) == jb || time.Since(start) < 5*time.Second {
			l.fail("没摆成要验的样子：旧裁判还在=%v，只过了 %v", born(judge) == jb, time.Since(start))
		}
		l.ok(os.Remove(l.home + "/slow-close"))
		l.settled()
	})
}

func r4Doors2(t *testing.T, f func(t *testing.T, l *lab)) {
	for _, door := range []string{"claude", "codex"} {
		t.Run(door, func(t *testing.T) { t.Parallel(); f(t, newLab(t, door, "rex")) })
	}
}
