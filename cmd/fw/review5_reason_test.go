package main

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
	"golang.org/x/sys/unix"
)

// 原则四：知道的原因带到人眼前。检查没跑成，两次以后停下来叫人：现状里要说得出是怎么没成的（退出几、被什么杀的、
// 结果缺在哪），和去哪个文件看它自己说的话。只说一句“检查跑不通”，人不知道从哪看起。
func TestFailedCheckSaysHowItFailed(t *testing.T) {
	fw := r5Built(t)
	for what, c := range map[string]struct{ script, says, file string }{
		"自己退出 7":    {`echo 缺依赖 >&2; exit 7`, `\b7\b`, "command.out"},
		"被强杀":       {`kill -9 $$`, `(?i)kill|\b9\b|杀`, "command.out"},
		"退出 0 没结果":  {`true`, `结果`, "result.json"},
		"结果不是 JSON": {`echo 不是 > "$FW_OUT/result.json"`, `(?i)invalid|JSON|无效|解不开|读取`, "result.json"},
		"少写一样":      {`echo '{}' > "$FW_OUT/result.json"`, `\bfails\b`, "result.json"},
		"有一条没写编号":   {`echo '{"fails":[{"text":"缺依赖"}]}' > "$FW_OUT/result.json"`, `\bid\b`, "result.json"},
		"有一条没写说明":   {`echo '{"fails":[{"id":"x1"}]}' > "$FW_OUT/result.json"`, `\btext\b`, "result.json"},
		"组长等不到锁":    {``, `jobs\.lock`, "jobs.lock"}, // 命令没起来，去哪看就是这把锁
		"两条编号一样":    {`echo '{"fails":[{"id":"x1","text":"甲"},{"id":"x1","text":"乙"}]}' > "$FW_OUT/result.json"`, `\bx1\b`, "result.json"},
	} {
		t.Run(what, func(t *testing.T) {
			j := s4Judge(t)
			task.Self = fw // 检查的组长由 fw 来当
			task.Save(task.Dir+"judge.json", proc.Judge{Record: proc.Self(), Gen: "j1"})
			task.Config.Check = []string{"/bin/sh", "-c", c.script}
			if c.script == "" {
				task.Config.MS.Job = 2000
				task.Save(task.Dir+"spec.json", task.Config)
			}
			task.Put(task.Config.Tree+"/code", []byte("A"), 0o600)
			v := j.snapshot()
			at := facts{Code: v.Code, Table: v.Table}
			j.record("step", at)
			done := at
			done.Receipt = j.Gate.Letter.ID
			j.record("step", done)
			for range 2 {
				if j.Stage != "check" {
					t.Fatalf("没摆成要验的样子：该在查，实际 %q", j.Stage)
				}
				j.start(v)
				if c.script == "" {
					r5HoldJobs(t, 0)
				}
				for end := time.Now().Add(20 * time.Second); !j.job.Done(); time.Sleep(10 * time.Millisecond) {
					if time.Now().After(end) {
						t.Fatal("检查一直没跑完")
					}
				}
				d := j.completed()
				if tree := j.releaseJob(); tree != "" {
					removeTree(tree)
				}
				d.Code, d.Table = v.Code, v.Table
				j.record("check.result", *d)
			}
			if !j.Gate.Paused {
				t.Fatal("没摆成要验的样子：两次没跑成，该停下来叫人")
			}
			said := j.warnings() + "\n" + j.Problem
			if strings.Contains(said, "结果缺失、字段无效或编号重复") {
				t.Errorf("三种毛病还是一句话说：%q", said)
			}
			if !regexp.MustCompile(c.says).MatchString(strings.ReplaceAll(said, task.Dir, "")) || !strings.Contains(said, c.file) {
				t.Errorf("停下来叫人，现状里说的是 %q：该说得出怎么没成的（%s）、去哪看（%s）", said, c.says, c.file)
			}
		})
	}
}

// r5Built 编一份 fw 给组长、worker 用。正在验改坏的那一版（FW_OVERLAY），编的就是那一版。
func r5Built(t *testing.T) string {
	t.Helper()
	fw := filepath.Join(t.TempDir(), "fw")
	args := []string{"build", "-o", fw}
	if over := os.Getenv("FW_OVERLAY"); over != "" {
		args = append(args, "-overlay="+over)
	}
	if out, err := exec.Command("go", append(args, ".")...).CombinedOutput(); err != nil {
		t.Fatalf("编不出 fw：%v\n%s", err, out)
	}
	return fw
}

// r5HoldJobs 等裁判把组长起出来，马上占住 jobs.lock：占满 long 才放；long 是 0，占到组长退了为止。机器忙时别的登记占着它，就是这样。
func r5HoldJobs(t *testing.T, long time.Duration) {
	t.Helper()
	var r struct {
		Phase  string
		Leader proc.Record
	}
	look := func() bool {
		files, _ := filepath.Glob(task.Dir + "jobs/*.json")
		return len(files) == 1 && task.Read(files[0], &r)
	}
	for end := time.Now().Add(20 * time.Second); !look() || r.Phase == "planned"; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("没摆成：组长一直没起来")
		}
	}
	f, err := os.OpenFile(task.Dir+"jobs.lock", os.O_RDWR|os.O_CREATE, 0o600)
	task.Must(err)
	task.Must(unix.Flock(int(f.Fd()), unix.LOCK_EX)) // 排在内核里等，裁判一放手就是它的
	if look() && r.Phase != "leader" && r.Phase != "ready" && r.Phase != "worker" {
		t.Fatalf("没摆成：占到锁时命令已经起了（%s）", r.Phase)
	}
	go func() {
		defer f.Close()
		for began := time.Now(); time.Since(began) < 20*time.Second; time.Sleep(10 * time.Millisecond) {
			if long != 0 && time.Since(began) >= long || long == 0 && r.Leader.PID != 0 && !r.Leader.Alive() {
				return
			}
			look()
		}
	}()
}

// 组长、worker 等 jobs.lock，用的是 ms.job（不写是三十秒），不是写死的三秒：占了四秒才放开，检查照样跑成。
func TestStartupLockWaitsTheWholeJobTime(t *testing.T) {
	fw := r5Built(t)
	j := s4Judge(t)
	task.Self = fw
	task.Save(task.Dir+"judge.json", proc.Judge{Record: proc.Self(), Gen: "j1"})
	task.Config.Check = []string{"/bin/sh", "-c", `echo '{"fails":[]}' > "$FW_OUT/result.json"`}
	task.Put(task.Config.Tree+"/code", []byte("A"), 0o600)
	v := j.snapshot()
	at := facts{Code: v.Code, Table: v.Table}
	j.record("step", at)
	at.Receipt = j.Gate.Letter.ID
	j.record("step", at)
	if j.Stage != "check" {
		t.Fatalf("没摆成要验的样子：该在查，实际 %q", j.Stage)
	}
	j.start(v)
	r5HoldJobs(t, 4*time.Second)
	for end := time.Now().Add(40 * time.Second); !j.job.Done(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("检查一直没跑完")
		}
	}
	d := j.completed()
	if tree := j.releaseJob(); tree != "" {
		removeTree(tree)
	}
	if d == nil || d.Result == nil {
		t.Errorf("锁只占了四秒，离 ms.job 还远，检查却没跑成：%+v", d)
	}
}

// 父子都不在了，最后那份现状又没在等人，哪儿都没留下原因：不能让人对着“在写”干等。那一行不动，提醒里加一句，叫你来，标成最后快照。
// 本来就在等人的、已经了结的、别处说得出原因的、父进程还在的，都不许加。
func TestStateSaysWhenNobodyIsLeft(t *testing.T) {
	type raw map[string]any
	dead := raw{"PID": os.Getpid(), "Born": 1, "Gen": "p1", "JudgeGen": "j1"}
	with := func(key string, v any) raw { r := maps.Clone(dead); r[key] = v; return r }
	why := raw{"Phase": "停止", "Reason": "摆好的原因", "At": 5}
	for _, c := range []struct {
		name         string
		run, failure any
		set          func(s *task.State)
		says         bool
		stop         bool // 按过停止的那一格：叫人再按停止，不叫人按做不成的 find
	}{
		{name: "没在等人", run: dead, says: true},
		{name: "以前崩过，早好了", run: dead, failure: raw{"Role": "judge", "Phase": "轮询", "Reason": "旧的", "At": 5, "Recovered": 9, "Count": 1}, says: true},
		{name: "按过停止，还没停妥", run: dead, set: func(s *task.State) { s.Stopped, s.Line = true, "正在停止" }, stop: true},
		{name: "本来就在等人", run: dead, set: func(s *task.State) { s.Line, s.Needs = "验过了，请确认交付", true }},
		{name: "已合并", run: dead, set: func(s *task.State) { s.Gate.Done, s.Line = true, "已合并" }},
		{name: "已停妥", run: dead, set: func(s *task.State) { s.Stopped, s.StopComplete, s.Line = true, true, "已停止" }},
		{name: "failure.json 有原因", run: dead, failure: raw{"Role": "judge", "Phase": "轮询", "Reason": "摆好的原因", "At": 5, "Count": 3, "Held": true}},
		{name: "run.json 记着为什么停住", run: with("Held", why)},
		{name: "run.json 记着停止没办成", run: with("StopFailed", why)},
		{name: "父进程还在", run: proc.RunRecord{Record: proc.Self(), Gen: "p1", JudgeGen: "j1"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			j := newJudge(t)
			j.Line = "在写 · 第 1 次"
			if c.set != nil {
				c.set(j.State)
			}
			task.Save(task.Dir+"state.json", published{j.State, "原来的提醒"})
			task.Save(task.Dir+"run.json", c.run)
			if c.failure != nil {
				task.Save(task.Dir+"failure.json", c.failure)
			}
			got := s3State(t)
			warning, _ := got["Warning"].(string)
			if says := strings.Contains(warning, "父进程不在了，没有留下原因"); says != c.says {
				t.Errorf("提醒里说没说父进程不在了、没有留下原因：该是 %v，看到 %q", c.says, warning)
			}
			if !strings.Contains(warning, "原来的提醒") {
				t.Errorf("原来的提醒丢了：%q", warning)
			}
			if c.says && (!strings.Contains(warning, task.Ctl("find", task.ID, task.Home)) || got["needs_you"] != true || got["snapshot"] != true || got["line"] != j.Line) {
				t.Errorf("该说接下来敲什么、叫你来、标成最后快照，那一行照旧是 %q，看到 needs_you=%v，snapshot=%v，line=%q，提醒 %q", j.Line, got["needs_you"], got["snapshot"], got["line"], warning)
			}
			if again, _ := got["line"].(string); c.stop {
				if again += "\n" + warning; !strings.Contains(again, task.Ctl("stop", task.ID, task.Home)) || strings.Contains(again, task.Ctl("find", task.ID, task.Home)) || got["needs_you"] != true {
					t.Errorf("停止没办完，该叫人再按停止，别叫人按 find：needs_you=%v，%q", got["needs_you"], again)
				}
				return
			}
			if !c.says && c.failure == nil && !strings.HasPrefix(c.name, "run.json") && (got["line"] != j.Line || got["needs_you"] != j.Needs) {
				t.Errorf("什么都不该加，该照旧是 needs_you=%v，%q，看到 %v，%q", j.Needs, j.Line, got["needs_you"], got["line"])
			}
		})
	}
}
