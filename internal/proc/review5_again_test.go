package proc

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/task"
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

// AM02 停不成，答复又写不出去：试过一回就不再自己试，等新投的停止，或者找回。每来一次再试一回。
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
			time.Sleep(2500 * time.Millisecond)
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
		task.Save(task.Dir+"in/s2.json", task.Message{Op: "stop"})
		settled("又投了一条停止", 2)
		task.Save(task.Dir+"in/f.json", task.Message{Op: "find"})
		settled("又按了找回", 3)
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
	task.Must(os.Rename(task.Dir+"run.json", task.Dir+"原来的"))
	task.Mk(task.Dir + "run.json")
	task.Put(task.Dir+"run.json/x", nil, 0o600) // 目录里有东西，原子改名也盖不掉
	task.Put(task.Dir+"s3-go", nil, 0o600)
	time.Sleep(1200 * time.Millisecond)
	if !parent.Alive() || !child.Alive() || s3Starts() != 1 {
		t.Fatalf("登记一次写不进去，父进程在=%v、裁判在=%v，起了 %d 次", parent.Alive(), child.Alive(), s3Starts())
	}
	task.Must(os.RemoveAll(task.Dir + "run.json"))
	task.Must(os.Rename(task.Dir+"原来的", task.Dir+"run.json"))
	waitFor(t, func() bool { var r RunRecord; return task.Read(task.Dir+"run.json", &r) && r.StopFailed.At == 0 })
}

// AM10 裁判死了，现状那份文件又读不明：不知道停没停妥，不再起裁判；父进程也不走，停住等人，话里说清哪个文件、怎么办。
// 照话把它删掉、按找回，就接着跑。
func TestUnreadableStateHoldsTheParent(t *testing.T) {
	for _, broken := range []string{"", "{}", `{"gate":{"La`} {
		s3Home(t, "s3-take", "s3-spoil")
		task.Put(task.Dir+"s3-spoil", []byte(broken), 0o600)
		parent := s3Run(t)
		waitFor(t, func() bool { return s3Failure(t).Held || !parent.Alive() })
		time.Sleep(1500 * time.Millisecond)
		if f := s3Failure(t); !parent.Alive() || !f.Held || s3Starts() != 1 ||
			!strings.Contains(f.String(), task.Dir+"state.json") || !strings.Contains(f.String(), "删掉") {
			t.Fatalf("现状是 %q：父进程在=%v，起了 %d 次裁判，记的是 %+v", broken, parent.Alive(), s3Starts(), f)
		}
		task.Must(os.Remove(task.Dir + "state.json"))
		task.Save(task.Dir+"in/f.json", task.Message{Op: "find"})
		waitFor(t, func() bool { var c Record; return s3Starts() == 2 && task.Read(task.Dir+"child", &c) && c.Alive() })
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
