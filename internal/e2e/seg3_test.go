package e2e

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

// 第 3 段：父进程监管子裁判。裁判起不来、还没接过收件，停止也要几秒内有明确答复；
// 同一处连着失败就停下等你；终端不读也不挡住裁判答话。

type s3Failure struct {
	Phase, Reason string
	Count         int
	Held          bool
	At, Recovered int64
}

// s3Doors 两种敲门各一块场地，都不开 Rex：这里验的是父子监管，和 Rex 无关。
func s3Doors(t *testing.T, f func(t *testing.T, l *lab)) {
	t.Helper()
	t.Parallel()
	for _, door := range []string{"claude", "codex"} {
		t.Run(door, func(t *testing.T) {
			t.Parallel()
			f(t, newLab(t, door, "none"))
		})
	}
}

func (l *lab) s3Failure() (f s3Failure) {
	json.Unmarshal([]byte(read(l.home+"/tasks/"+l.task+"/failure.json")), &f)
	return
}

func (l *lab) s3KillJudge() {
	l.Helper()
	_, judge := l.runs()
	if judge == 0 {
		l.fail("找不到裁判")
	}
	l.kill(judge, born(judge))
}

// 裁判被强杀，父进程重起的那一个卡在接过收件之前（认领信箱那里）。这时按停止：父进程几秒内替它答，
// 说清是裁判还没接过收件；放开以后，那个裁判看到已经停着，自己退出，不再把这个停止办一遍。
func TestStopBeforeJudgeTakesInbox(t *testing.T) {
	s3Doors(t, func(t *testing.T, l *lab) {
		l.r4Use(r4OverlayFw(t, "s3-hang", "../../cmd/fw/judge.go", `	status.Phase = "认领信箱"`,
			`	status.Phase = "认领信箱"; for { if _, e := os.Stat(task.Home + "/s3-hang"); e != nil { break }; time.Sleep(20 * time.Millisecond) }`))
		l.r4Idle()
		l.write(l.home+"/s3-hang", "")
		_, old := l.runs()
		l.s3KillJudge()
		l.poll("父进程重起了一个裁判", func() bool { _, j := l.runs(); return j != 0 && j != old })
		code, out, took := l.r4Timed("stop")
		if code == 0 || code == 5 || !strings.Contains(out, "尚未接管收件") || took > 8*time.Second {
			l.fail("裁判还没接过收件时按停止：%s 后退出 %d，说的是 %q", took, code, out)
		}
		l.ok(os.Remove(l.home + "/s3-hang"))
		l.poll("卡住的裁判看到停着，自己退了", func() bool { _, j := l.runs(); return j == 0 })
		if strings.Contains(read(l.home+"/tasks/"+l.task+"/events.jsonl"), `"kind":"ctl.stop"`) {
			l.fail("父进程已经答过这个停止，裁判又办了一遍")
		}
		l.must("resume")
		l.poll("按继续以后裁判又起来了", func() bool { _, j := l.runs(); return j != 0 })
		l.must("stop")
		l.poll("都退了", l.noRun)
		l.settled()
	})
}

// 规格坏了：裁判每次都在读规格时失败。连着三次就停下，不再自己起；停止照样几秒内有答复、说清卡在哪；
// 修好以后按继续，裁判起来，故障记成已恢复。
func TestBrokenSpecStillAnswersStop(t *testing.T) {
	s3Doors(t, func(t *testing.T, l *lab) {
		l.r4Idle()
		spec := l.home + "/tasks/" + l.task + "/spec.json"
		good := read(spec)
		l.write(spec, good[:len(good)/2])
		l.s3KillJudge()
		l.poll("连着失败三次、停了重启", func() bool { return l.s3Failure().Held })
		f := l.s3Failure()
		if f.Count != 3 || f.Phase != "读取规格" {
			l.fail("停下时的故障记录不对：%+v", f)
		}
		time.Sleep(2500 * time.Millisecond)
		if g := l.s3Failure(); g.At != f.At {
			l.fail("停了重启以后又自己起了裁判：%+v", g)
		}
		code, out, took := l.r4Timed("stop")
		if code == 0 || code == 5 || !strings.Contains(out, "读取规格") || took > 6*time.Second {
			l.fail("规格坏了按停止：%s 后退出 %d，说的是 %q", took, code, out)
		}
		l.write(spec, good)
		if code, out, _ := l.r4Timed("resume"); code == 5 {
			l.fail("修好了按继续，没人答：%s", out)
		}
		l.poll("修好以后裁判起来了", func() bool { _, j := l.runs(); return j != 0 })
		l.poll("故障记成已恢复", func() bool { return l.s3Failure().Recovered != 0 })
		l.must("stop")
		l.poll("都退了", l.noRun)
		l.settled()
	})
}

// s3Fill 把管道写满：之后谁往里写都会卡住，像是一个停住不读的终端。
func (l *lab) s3Fill(w *os.File) {
	l.Helper()
	fd := int(w.Fd())
	l.ok(syscall.SetNonblock(fd, true))
	chunk := []byte(strings.Repeat("x", 4096))
	for {
		if _, err := syscall.Write(fd, chunk); err != nil {
			break
		}
	}
	l.ok(syscall.SetNonblock(fd, false))
}

// 飞轮那一格的终端停住不读（父进程、裁判的输出都接在一根写满的管道上）：暂停、继续、停止照样几秒内答复。
func TestBlockedOutputDoesNotBlockControl(t *testing.T) {
	s3Doors(t, func(t *testing.T, l *lab) {
		l.r4Idle()
		l.killBoth()
		l.poll("父子都没了", l.noRun)
		r, w, err := os.Pipe()
		l.ok(err)
		defer r.Close()
		l.s3Fill(w)
		c := exec.Command(l.fw, "run", l.task)
		c.Env, c.Stdout, c.Stderr = l.env(), w, w
		c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		l.ok(c.Start())
		w.Close()
		go c.Wait()
		l.poll("裁判起来了", func() bool { _, j := l.runs(); return j != 0 })
		for _, op := range []string{"pause", "resume", "pause", "resume", "stop"} {
			if code, out, took := l.r4Timed(op); code != 0 || took > 5*time.Second {
				l.fail("终端不读，按 %s：%s 后退出 %d，%s", op, took, code, out)
			}
		}
		l.poll("都退了", l.noRun)
		l.settled()
	})
}

// s3CrashHeld 连着强杀裁判，杀到父进程停下不再自动重启。
func (l *lab) s3CrashHeld() s3Failure {
	l.Helper()
	for range 3 {
		l.poll("裁判接过了收件", func() bool {
			_, j := l.runs()
			f := l.s3Failure()
			return j != 0 && (f.Count == 0 || f.Recovered != 0)
		})
		l.s3KillJudge()
	}
	l.poll("连着失败三次、停了重启", func() bool { return l.s3Failure().Held })
	return l.s3Failure()
}

// 停了自动重启以后按找回：和继续一样是你明确要它再试，裁判要回来；可你按的暂停不能顺带解掉。
// 父进程还在等你、父进程也没了，两种都要行。
func TestFindRetriesHeldJudgeWithoutResuming(t *testing.T) {
	for _, dead := range []bool{false, true} {
		t.Run(map[bool]string{false: "父进程还在", true: "父进程也没了"}[dead], func(t *testing.T) {
			s3Doors(t, func(t *testing.T, l *lab) {
				l.r4Idle()
				l.must("pause")
				l.s3CrashHeld()
				if dead {
					parent, _ := l.runs()
					l.kill(parent, born(parent))
					l.poll("都没了", l.noRun)
				}
				if code, out, _ := l.r4Timed("find"); code != 0 {
					l.fail("停了自动重启以后按找回，退出 %d：%s", code, out)
				}
				if p, j := l.runs(); p == 0 || j == 0 {
					l.fail("找回说好了，父子却没有都在：%d %d", p, j)
				}
				if s := l.state(); !s.Gate.Paused {
					l.fail("按的是找回，你按的暂停却被解掉了")
				}
				if f := l.s3Failure(); f.Held || f.Recovered == 0 {
					l.fail("找回以后故障没记成已恢复：%+v", f)
				}
				if log := read(l.home + "/tasks/" + l.task + "/events.jsonl"); strings.Contains(log, `"kind":"ctl.resume"`) || strings.Contains(log, `"kind":"ctl.find"`) {
					l.fail("找回被记成了业务指令")
				}
				l.must("resume")
				l.must("stop")
				l.poll("都退了", l.noRun)
				l.settled()
			})
		})
	}
}

// 没修好就按找回：再给三次，还不行就说清原因、退出非 0，不再接着起；修好以后再按一次才起来。
func TestFindRetryStopsAfterThreeFailures(t *testing.T) {
	s3Doors(t, func(t *testing.T, l *lab) {
		l.r4Idle()
		events := l.home + "/tasks/" + l.task + "/events.jsonl"
		l.must("pause") // 停稳了再弄坏，好原样修回去
		good := read(events)
		l.write(events, good+"{坏了}\n")
		l.s3KillJudge()
		l.poll("连着失败三次、停了重启", func() bool { return l.s3Failure().Held })
		first := l.s3Failure()
		code, out, _ := l.r4Timed("find")
		again := l.s3Failure()
		if code == 0 || code == 5 || !strings.Contains(out, "找回失败") || !again.Held || again.Count != 3 || again.At == first.At {
			l.fail("没修好就按找回：退出 %d，说的是 %q，故障 %+v", code, out, again)
		}
		time.Sleep(2500 * time.Millisecond)
		if f := l.s3Failure(); f.At != again.At {
			l.fail("找回失败以后又自己起了裁判：%+v", f)
		}
		l.write(events, good)
		l.must("find")
		if _, j := l.runs(); j == 0 {
			l.fail("修好以后找回说好了，裁判却不在")
		}
		l.must("stop")
		l.poll("都退了", l.noRun)
		l.settled()
	})
}

// 钩子叫醒不是你按的：停了自动重启、父进程也没了，客户端说一句话只能把父进程叫起来等你，不能又白得三次机会。
func TestHookWakeKeepsHeldFailure(t *testing.T) {
	s3Doors(t, func(t *testing.T, l *lab) {
		l.r4Idle()
		held := l.s3CrashHeld()
		parent, _ := l.runs()
		l.kill(parent, born(parent))
		l.poll("都没了", l.noRun)
		l.say(rule{})
		l.poll("钩子叫起了父进程", func() bool { p, _ := l.runs(); return p != 0 })
		for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			if _, j := l.runs(); j != 0 {
				l.fail("钩子叫醒就又起了裁判")
			}
		}
		if f := l.s3Failure(); !f.Held || f.Count != 3 || f.At != held.At {
			l.fail("钩子叫醒动了故障记录：%+v，原来 %+v", f, held)
		}
		l.must("find")
		l.must("stop")
		l.poll("都退了", l.noRun)
		l.settled()
	})
}
