package main

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

type issue struct{ ID, Text string }
type result struct {
	Fails, Open []issue
	Proof       string
	Kept        *bool
}

func (r result) valid(stage string) bool {
	switch stage {
	case "verify":
		return slices.Contains([]string{"成立", "不成立", "核对不了"}, r.Proof)
	case "appeal":
		return r.Kept != nil
	}
	if stage == "check" && r.Fails == nil {
		return false
	}
	if stage == "review" && r.Open == nil {
		return false
	}
	for _, i := range slices.Concat(r.Fails, r.Open) {
		// 编号原样占信里的一格，不能含分隔符或换行。
		if i.ID == "" || i.Text == "" || strings.ContainsRune(i.ID, '：') ||
			strings.ContainsFunc(i.ID, unicode.IsSpace) || strings.ContainsFunc(i.ID, unicode.IsControl) {
			return false
		}
	}
	return true
}
func (j *runner) jobKey() []string {
	g := j.Gate
	key := []string{task.Num(g.Segment), task.Num(g.Contract)}
	switch j.Stage {
	case "check", "review":
		return append(key, task.Num(g.Check.N), g.Check.Key.Code)
	case "verify":
		return append(key, j.Dispute.ID)
	case "appeal":
		return append(key, task.Num(g.Wait.ID))
	}
	return nil
}

func (j *runner) start(t task.Snapshot) {
	s, g, c := j.State, j.Gate, task.Config
	n, cmd := s.Seq, c.Verify
	switch s.Stage {
	case "check":
		n, cmd = g.Check.N, c.Check
	case "review":
		n, cmd = g.Check.N, c.Review
	case "appeal":
		n, cmd = g.Wait.ID, c.Appeal
	}
	dir := task.Dir + "rounds/" + task.Num(n) + "/" + s.Stage + "-" + task.Token()
	tree, out := dir+"/tree", dir+"/out"
	if err := t.Freeze(tree); err != nil {
		removeTree(tree)
		j.record("unreadable", facts{ID: err.Error()})
		return
	}
	task.Mk(out)
	env := append(hook.CleanEnv(), "FW_HOME="+task.Home, "FW_TASK="+task.ID, "FW_SEGMENT="+task.Num(g.Segment), "FW_CONTRACT="+task.Num(g.Contract), "FW_TREE="+t.Code, "FW_CASES="+tree+"/.fw/cases.json", "FW_OUT="+out)
	if s.Stage == "verify" || s.Stage == "appeal" {
		env = append(env, "FW_ISSUE="+s.Dispute.Issue, "FW_EVIDENCE="+s.Dispute.Evidence)
	}
	j.job = proc.Start(s.Stage, cmd, tree, out, env, j.jobKey()...)
}
func (j *runner) cancel() {
	if j.job == nil {
		return
	}
	if err := j.job.Stop(time.Now().Add(proc.ExitWait)); err != nil {
		j.report("jobs", err)
	} else if j.job.Kind != "queue" {
		removeTree(filepath.Join(filepath.Dir(j.job.Out), "tree"))
	}
	j.job = nil
}

func (j *runner) collect() {
	job := j.job
	ok, err := job.Result()
	j.cancel()
	if j.Cleanup || task.Orphaned() {
		return
	}
	if job.Kind == "queue" {
		j.knocked(ok)
		return
	}
	var r result
	d := facts{}
	if ok {
		err = task.ReadJSON(job.Out+"/result.json", &r)
		if err == nil && r.valid(job.Kind) {
			d.Result = &r
		}
	}
	if err != nil && !os.IsNotExist(err) {
		d.Problem = err.Error()
	}
	j.record(job.Kind+".result", d)
}

func (j *runner) currentJob(t task.Snapshot) bool {
	if j.job.Kind != "queue" {
		return j.job.Kind == j.Stage && j.active(t) && j.job.Matches(j.jobKey()...)
	}
	if !hook.Pending(j.State) {
		return false
	}
	r := j.seat("dev", j.Gate.Launch)
	return r.Alive() && j.job.Matches(hook.QueueKey(j.State, r)...)
}

func (j *runner) knocked(ok bool) {
	if ok {
		j.record("sent", facts{})
	} else {
		j.record("missing", facts{})
	}
}

func (j *runner) finish(r *result, w gate.Seen) {
	s, g := j.State, j.Gate
	if r == nil {
		if s.Stage == "verify" {
			s.Proof = "核对不了"
			s.Stage = ""
			return
		}
		s.Failures++
		if s.Failures >= 2 {
			s.Hold("jobs", true)
		}
		return
	}
	s.Failures = 0
	ids := func(list []issue) []string {
		var v []string
		for _, i := range list {
			s.Texts[s.Stage+" "+i.ID] = i.Text
			// 检查程序提供稳定的错误描述，显示时仍用原编号。
			if s.Stage == "check" {
				i.ID += "\x00" + i.Text
			}
			v = append(v, i.ID)
		}
		return v
	}
	switch s.Stage {
	case "verify":
		s.Proof = r.Proof
	case "appeal":
		g.AppealReply(g.Wait.ID, *r.Kept, w)
	case "check":
		if len(r.Fails) == 0 {
			s.Stage = "review"
			return
		}
		g.CheckDone(g.Check.N, "checks", ids(r.Fails), nil)
	case "review":
		stage := "review"
		if len(r.Open) == 0 {
			stage = "pass"
		}
		g.CheckDone(g.Check.N, stage, nil, ids(r.Open))
	}
	s.Stage = ""
}
func (j *runner) active(t task.Snapshot) bool {
	g := j.Gate
	switch j.Stage {
	case "check", "review":
		return g.Check != nil && g.Check.Key == (gate.Key{Segment: g.Segment, Code: t.Code, Table: t.Table, Contract: g.Contract})
	case "appeal":
		return g.Wait != nil && g.Wait.Kind == "appeal"
	case "verify":
		return j.pendingDispute() && j.Dispute.Contract == g.Contract && g.Wait == nil
	}
	return false
}

// 每次检查独占一个目录。保留结果和日志，只删能用 Git 重建的副本。
func removeTree(path string) {
	task.Point("remove")
	task.Must(os.RemoveAll(path))
}

// 各组的错误可能合在一起。交接打断了一把锁，不能抹掉另一组的清理失败。
func cleanupFailure(err error) error {
	if !errors.Is(err, context.Canceled) {
		return err
	}
	var joined interface{ Unwrap() []error }
	if !errors.As(err, &joined) {
		return nil
	}
	var failures []error
	for _, cause := range joined.Unwrap() {
		failures = append(failures, cleanupFailure(cause))
	}
	return errors.Join(failures...)
}

func (j *runner) report(kind string, err error) {
	if err := cleanupFailure(err); err != nil {
		msg := err.Error()
		if j.Cleanup {
			msg = j.Problem + "\n" + msg
		}
		j.record("cleanup", facts{ID: kind, Problem: msg})
	}
}
func (j *runner) recoverGroups() {
	if j.Stopped {
		end := time.Now().Add(8 * time.Second)
		j.report("jobs", proc.StopJobs(j.job, end))
		j.job = nil
		// 先把信号发完，删副本不能占掉后面座位的清理时间。
		if j.sweep(true, end) {
			j.record("stopped", facts{})
			// 重放停止时还没认领窗格。回收不是收组的前提。
			task.Try(func() {
				h := j.h
				if h == nil {
					h = host.Load(false)
				}
				h.Collect(true)
			})
		}
	} else {
		end := time.Now().Add(proc.ExitWait)
		jobs, seat := proc.Sweep(end)
		retrySeats := slices.Contains(j.Held, "seat") && j.Mailbox == ""
		j.report("seat", seat)
		j.report("jobs", jobs)
		if retrySeats {
			j.sweepRoles(false, end)
		}
	}
	if j.Cleanup || task.Orphaned() {
		return
	}
	paths, err := fs.Glob(os.DirFS(task.Dir), "rounds/*/*/tree")
	task.Must(err)
	for _, p := range paths {
		if j.status != nil {
			j.status.Enter("删除旧检查副本 " + p)
		}
		removeTree(task.Dir + p)
	}
}
