package proc

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/task"
	"golang.org/x/sys/unix"
)

// 第十六轮评审（AM01–AM14）：停止也有总数；停没停妥读不明，就是不知道；写不成、读不明都不许带走父进程。

// AM09 停没停妥：文件不在才算没有。读不出、能解析却没有内容，都是不知道，要报错，不许答“没停”。
func TestStopIsUnknownUnlessTheFileSaysSo(t *testing.T) {
	const run, over = `{"gate":{"Launch":1}}`, `{"gate":{"Launch":1},"StopComplete":true}`
	for name, c := range map[string]struct {
		state, run    string // "" 是没有这个文件；"-" 是有、不让读
		done, unknown bool
	}{
		"两份都没有":          {"", "", false, false},
		"现状说没停":          {run, "", false, false},
		"现状说停妥了":         {over, "", true, false},
		"现状好好的，父登记坏了":    {run, "{", false, false},
		"现状是空对象":         {"{}", "", false, true},
		"现状是空对象，父登记说停妥了": {"{}", `{"Exit":"任务已停止"}`, false, true},
		"现状是 null":       {"null", "", false, true},
		"现状只有半份":         {`{"gate":{"La`, "", false, true},
		"现状不让读":          {"-", "", false, true},
		"现状没有，父登记说停妥了":   {"", `{"Exit":"任务已停止"}`, true, false},
		"现状没有，父登记说正常退出":  {"", `{"Exit":"父进程已正常退出"}`, false, false},
		"现状没有，父登记只有半份":   {"", `{"Exit":"任务`, false, true},
		"现状没有，父登记不让读":    {"", "-", false, true},
	} {
		t.Run(name, func(t *testing.T) {
			s7Home(t)
			for file, text := range map[string]string{"state.json": c.state, "run.json": c.run} {
				switch path := task.Dir + file; text {
				case "":
				case "-":
					task.Put(path, []byte(run), 0o000)
				default:
					task.Put(path, []byte(text), 0o600)
				}
			}
			done, err := ReadStop()
			if (err != nil) != c.unknown || done != c.done && err == nil {
				t.Errorf("停妥了=%v、读不明=%v，得到 %v、%v", c.done, c.unknown, done, err)
			}
			if err != nil && !strings.Contains(err.Error(), ".json") {
				t.Errorf("没说是哪个文件：%v", err)
			}
		})
	}
}

// beats 等父进程（测试替身）自己又走了 n 拍，一拍 100 毫秒，和它看收件夹一样勤。机器忙的时候它走得慢，这里也跟着等。
// 要看“它不再动手”，等的是它有过机会、没动手，不是墙上过了几秒。它没了就不等了。
func r5Beats(t *testing.T, parent Record, n int) {
	t.Helper()
	count := func() int { all, _ := os.ReadDir(task.Dir + "s3-beat"); return len(all) }
	was := count()
	for end := time.Now().Add(time.Minute); parent.Alive() && count() < was+n; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("没摆成：父进程一分钟走不完 %d 拍", n)
		}
	}
}

// parked 是父进程自己停住等人记的那一笔（run.json 的 Held）：为什么、什么时候。
func r5Parked() (held struct {
	Reason string
	At     int64
}) {
	var r struct {
		Held *struct { // 约定见 docs/files.md“停止”
			Reason string
			At     int64
		}
	}
	if task.Read(task.Dir+"run.json", &r) && r.Held != nil {
		held.Reason, held.At = r.Held.Reason, r.Held.At
	}
	return
}

// AM02 停不成，答复又写不出去：试过一回就不再自己试，等新投的停止，或者找回、继续。每来一次再试一回；父进程换了一个，也算新的一回。
// 这些都不碰 failure.json：以前没有就还是没有，以前有就一个字不动，重起以前的清理没收完也不往里接。
func TestStopThatCannotBeAnsweredIsTriedOnce(t *testing.T) {
	for _, old := range []string{"", `{"Judge":{},"Role":"judge","Phase":"重放","Reason":"旧原因","At":7,"Recovered":0,"Count":2,"Held":false,"Retry":""}`} {
		s3Home(t, "s3-fail")
		if old != "" {
			task.Put(task.Dir+"failure.json", []byte(old), 0o600)
		}
		task.Mk(task.Dir + "jobs")
		task.Put(task.Dir+"jobs/坏的.json", []byte("{"), 0o600) // 清理收不完
		task.Must(os.Chmod(task.Dir+"out", 0o500))
		t.Cleanup(func() { os.Chmod(task.Dir+"out", 0o700) })
		task.Save(task.Dir+"in/s.json", task.Message{Op: "stop"})
		parent := s3Run(t)
		settled := func(what string, want int) {
			t.Helper()
			waitFor(t, func() bool { return s3Starts() >= want })
			r5Beats(t, parent, 25)
			if n := s3Starts(); n != want {
				t.Fatalf("%s，一共该起 %d 次裁判，起了 %d 次", what, want, n)
			}
			if !parent.Alive() {
				t.Fatalf("%s，父进程没了", what)
			}
			if now, _ := os.ReadFile(task.Dir + "failure.json"); string(now) != old {
				t.Fatalf("%s，动了 failure.json：\n原来 %s\n现在 %s", what, old, now)
			}
		}
		settled("停不成、答不出", 1)
		for n, c := range []struct{ what, op string }{{"又投了一条停止", "stop"}, {"又按了找回", "find"}, {"又按了继续", "resume"}, {"又按了一次继续", "resume"}} {
			task.Save(task.Dir+"in/"+task.Num(n)+".json", task.Message{Op: c.op})
			settled(c.what, n+2)
		}
		parent.Kill(false, soon())
		waitFor(t, func() bool { return !parent.Alive() })
		parent = s3Run(t)
		// 换了一代算新的一回：那条停止再试一回。旧的找回、继续也还在收件夹里，各算一回也行，一起算也行；要的是有数、停得下来。
		waitFor(t, func() bool { return s3Starts() >= 6 })
		r5Beats(t, parent, 25)
		n := s3Starts()
		r5Beats(t, parent, 25)
		if now := s3Starts(); n > 9 || now != n || !parent.Alive() {
			t.Fatalf("父进程被杀了又带回来，最多再试 4 回就该等着：起了 %d 次，又过一阵 %d 次，父进程在=%v", n-5, now-5, parent.Alive())
		}
		if now, _ := os.ReadFile(task.Dir + "failure.json"); string(now) != old {
			t.Fatalf("父进程被杀了又带回来，动了 failure.json：\n原来 %s\n现在 %s", old, now)
		}
	}
}

// AM12 裁判站稳了，要把“上回没停成”那一条清掉，偏偏写不进去：父进程和正在干活的裁判都不能跟着走；写得进了再清。
func TestClearingAStopFailureDoesNotStopTheJudge(t *testing.T) {
	s3Home(t, "s3-take", "s3-late")
	var old RunRecord
	old.StopFailed.Phase, old.StopFailed.Reason, old.StopFailed.At = "清理", "旧的", 7
	task.Save(task.Dir+"run.json", old)
	parent := s3Run(t)
	var child Record
	waitFor(t, func() bool { return task.Read(task.Dir+"child", &child) && child.Alive() })
	// 两次都用交换。先删目录再放回旧文件，会盖掉父进程在两步之间刚写好的登记。
	current, spare := task.Dir+"run.json", task.Dir+"占位"
	task.Mk(spare)
	task.Put(spare+"/x", nil, 0o600)
	swap := func() { task.Must(unix.RenamexNp(current, spare, unix.RENAME_SWAP)) }
	swap()
	var want RunRecord
	if !task.Read(spare, &want) || want.PID != parent.PID || want.StopFailed != old.StopFailed {
		t.Fatalf("没摆成：父进程没有带上原来的停止失败记录：%+v", want)
	}
	task.Put(task.Dir+"s3-go", nil, 0o600)
	waitFor(t, func() bool {
		var j Judge
		return task.Read(task.Dir+"judge.json", &j) && j.Recovered != 0 || !parent.Alive()
	})
	r5Beats(t, parent, 12)
	if !parent.Alive() || !child.Alive() || s3Starts() != 1 {
		t.Fatalf("登记一次写不进去，父进程在=%v、裁判在=%v，起了 %d 次", parent.Alive(), child.Alive(), s3Starts())
	}
	swap()
	want.StopFailed = stopNote{}
	var got RunRecord
	waitFor(t, func() bool {
		got = RunRecord{}
		return task.Read(current, &got) && got.StopFailed.At == 0
	})
	if got != want || !parent.Alive() || !child.Alive() || s3Starts() != 1 {
		t.Fatalf("恢复后只该清掉停止失败那一条，父进程和裁判照旧：%+v，想要 %+v，起了 %d 次", got, want, s3Starts())
	}
}

// AM10 裁判死了，现状那份文件的内容又是坏的：不知道停没停妥，不再起裁判；父进程也不走，停住等人，话里说清哪个文件、怎么办。
// 停住记在 run.json 里，现状看得到；failure.json 照旧只有裁判死的那一笔。照话把坏的删掉，按找回或继续，就接着跑，那一笔也清掉。
// 系统说读不了的要看三眼，见 internal/e2e/review5_unread_test.go。
func TestUnreadableStateHoldsTheParent(t *testing.T) {
	for broken, op := range map[string]string{"": "find", "{}": "resume", `{"gate":{"La`: "find"} {
		s3Home(t, "s3-take", "s3-spoil")
		task.Put(task.Dir+"s3-spoil", []byte(broken), 0o600)
		parent := s3Run(t)
		waitFor(t, func() bool { return r5Parked().At != 0 || !parent.Alive() })
		r5Beats(t, parent, 15)
		if h := r5Parked(); !parent.Alive() || h.At == 0 || s3Starts() != 1 || !strings.Contains(h.Reason, task.Dir+"state.json") || !strings.Contains(h.Reason, "删掉") {
			t.Fatalf("现状是 %q：父进程在=%v，起了 %d 次裁判，run.json 里记的是 %+v", broken, parent.Alive(), s3Starts(), h)
		}
		if f := s3Failure(t); strings.Contains(f.Reason, "state.json") {
			t.Fatalf("停住等人写进了 failure.json：%+v", f)
		}
		task.Must(os.Remove(task.Dir + "state.json"))
		task.Save(task.Dir+"in/f.json", task.Message{Op: op})
		waitFor(t, func() bool { var c Record; return s3Starts() == 2 && task.Read(task.Dir+"child", &c) && c.Alive() })
		waitFor(t, func() bool { return r5Parked().At == 0 })
	}
}

// AM13 排着等运行锁的那一份，拿到锁的时候已经停妥了：说一句，什么都不起、什么都不写。
func TestRunQueuedBehindAStopStartsNothing(t *testing.T) {
	s7Home(t)
	spec := task.Spec{}
	spec.MS.Run = 20000
	task.Save(task.Dir+"spec.json", spec)
	lock := MustLock(task.Dir+"run.lock", time.Time{})
	c := testRun()
	c.Env = append(os.Environ(), "REX_BLOCK=another")
	var said strings.Builder
	c.Stdout, c.Stderr = &said, &said
	task.Must(c.Start())
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	waitFor(t, func() bool { _, err := os.Stat(task.Generation("r2").Starting()); return err == nil })
	task.Put(task.Dir+"state.json", []byte(`{"gate":{"Launch":1},"StopComplete":true}`), 0o600)
	lock.Close()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		c.Process.Kill()
		<-done
		t.Fatal("已经停妥了，它还接手了")
	}
	if _, err := os.Stat(task.Dir + "run.json"); !os.IsNotExist(err) || !strings.Contains(said.String(), Stopped) {
		t.Errorf("已经停妥了，它登记了自己（%v），说的是 %q", err, said.String())
	}
}

// BF02 停住等人的父进程也没了（关机、关掉那一格都一样），你照话把坏的删掉、按了找回：新起的这一份看得明白、裁判也在干活，
// 登记里就不许还留着上一位停住的那一笔，不然现状一直叫你去删一份好好的文件，按什么都消不掉。
func TestHeldNoteGoesWithTheParentThatWroteIt(t *testing.T) {
	for name, state := range map[string]string{"现状删掉了": "", "现状换回好的": `{"gate":{"Launch":1}}`} {
		t.Run(name, func(t *testing.T) {
			s3Home(t, "s3-take")
			if state != "" {
				task.Put(task.Dir+"state.json", []byte(state), 0o600)
			}
			old := RunRecord{Record: Record{PID: 999999, Born: 1}, Gen: "p0", JudgeGen: "j0", Since: 1}
			old.Held.Reason, old.Held.At = "不知道停没停妥："+task.Dir+"state.json", 7
			task.Save(task.Dir+"run.json", old)
			parent := s3Run(t)
			waitFor(t, func() bool {
				var c Record
				var j Judge
				return task.Read(task.Dir+"child", &c) && c.Alive() && task.Read(task.Dir+"judge.json", &j) && j.Recovered != 0 || !parent.Alive()
			})
			r5Beats(t, parent, 10)
			if h := r5Parked(); !parent.Alive() || h.At != 0 || s3Starts() != 1 {
				t.Fatalf("裁判好好干着，登记里还说停着：父进程在=%v，起了 %d 次裁判，记的是 %+v", parent.Alive(), s3Starts(), h)
			}
		})
	}
}

// 父进程因为现状读不明停住等人；你照话修好、按了找回，才看出来早就停妥了：说一声，自己也退，不留着。
func TestHeldParentLeavesOnceItSeesTheStop(t *testing.T) {
	for _, op := range []string{"find", "resume"} {
		t.Run(op, func(t *testing.T) {
			s3Home(t, "s3-take", "s3-spoil")
			task.Put(task.Dir+"s3-spoil", nil, 0o600)
			parent := s3Run(t)
			waitFor(t, func() bool { return r5Parked().At != 0 || !parent.Alive() })
			if h := r5Parked(); !parent.Alive() || h.At == 0 {
				t.Fatalf("没摆成：父进程没有停住等人：在=%v，%+v", parent.Alive(), h)
			}
			task.Put(task.Dir+"state.json", []byte(`{"gate":{"Launch":1},"StopComplete":true}`), 0o600)
			task.Save(task.Dir+"in/f.json", task.Message{Op: op})
			for end := time.Now().Add(10 * time.Second); parent.Alive(); time.Sleep(20 * time.Millisecond) {
				if time.Now().After(end) {
					t.Fatalf("已经停妥了，父进程还留着：起过 %d 次裁判，登记是 %+v", s3Starts(), r5Parked())
				}
			}
			if s3Starts() != 1 {
				t.Errorf("已经停妥了，又起了裁判：一共 %d 次", s3Starts())
			}
		})
	}
}

// 你按过 find，裁判还没来得及读就崩了：流水一个字没长，原件还在收件夹里。这一次也算你按过，从头数；同一条只算一次。
func TestAFindNotYetReadStartsTheCountOver(t *testing.T) {
	s3Home(t, "s3-fail")
	task.Put(task.Dir+"events.jsonl", []byte(`{"seq":1,"kind":"restart","data":{}}`+"\n"), 0o600)
	s := supervisor{show: func(string) {}}
	crash := func(what string, want int) {
		t.Helper()
		if s.fail("judge", "运行裁判", errors.New("signal: killed")); s.f.Count != want || s.f.Held {
			t.Fatalf("%s，该是连着第 %d 次、不停；数的是第 %d 次，停了=%v", what, want, s.f.Count, s.f.Held)
		}
	}
	crash("才崩了一次", 1)
	crash("才崩了两次", 2)
	task.Save(task.Dir+"in/f1.json", task.Message{Op: "find", NoteOnly: true})
	crash("你按过 find 才崩了一次", 1)
	crash("同一条还在收件夹里，不再算一次", 2)
}
