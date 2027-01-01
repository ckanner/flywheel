package e2e

import (
	"os"
	"os/exec"
	"testing"
	"time"
)

// 第 4 段：git 挂住了（盘卡死、有人拿着锁），裁判照样几秒内答得上暂停和停止；放开以后接着走，不留下出错的样子。
func TestPauseAndStopInterruptGit(t *testing.T) {
	s3Doors(t, func(t *testing.T, l *lab) {
		git, err := exec.LookPath("git")
		l.ok(err)
		// 这一版 fw 用场地里的 s4-git：平常就是真的 git，s4-git-hang 在的时候挂住
		l.r4Use(r4OverlayFw(t, "s4-git", "../task/tree.go", `gitWait, "git", append(`, `gitWait, Home+"/s4-git", append(`))
		hang := l.home + "/s4-git-hang"
		l.ok(os.MkdirAll(l.home, 0o700))
		l.ok(os.WriteFile(l.home+"/s4-git", []byte("#!/bin/sh\nif test -e "+hang+"; then : > "+hang+".seen; exec sleep 30; fi\nexec "+git+" \"$@\"\n"), 0o700))
		l.r4Idle()
		for _, op := range []string{"pause", "stop"} {
			l.write(hang, "")
			l.poll("裁判卡在 git 上", func() bool { _, err := os.Stat(hang + ".seen"); return err == nil })
			code, out, took := l.r4Timed(op)
			if code != 0 || took > 4*time.Second {
				l.fail("git 挂着，按 %s：%s 后退出 %d，%s", op, took, code, out)
			}
			l.ok(os.Remove(hang))
			os.Remove(hang + ".seen")
			if op == "pause" {
				l.must("resume")
				if s := l.state(); s.Gate.Paused {
					l.fail("放开以后按继续，还停着：%s", s.Line)
				}
			}
		}
		l.poll("都退了", l.noRun)
		l.settled()
	})
}
