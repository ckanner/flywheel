package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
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
		return r.Fails == nil && r.Open == nil && r.Kept == nil && slices.Contains([]string{"成立", "不成立", "核对不了"}, r.Proof)
	case "appeal":
		return r.Fails == nil && r.Open == nil && r.Proof == "" && r.Kept != nil
	}
	check := stage == "check" && r.Fails != nil && r.Open == nil
	review := stage == "review" && r.Open != nil && r.Fails == nil
	if (!check && !review) || r.Kept != nil || r.Proof != "" {
		return false
	}
	seen := map[string]bool{}
	for _, i := range slices.Concat(r.Fails, r.Open) {
		if seen[i.ID] {
			return false
		}
		seen[i.ID] = true
		// 编号原样占信里的一格，不能含分隔符或换行。
		if i.ID == "" || strings.TrimSpace(i.Text) == "" || strings.ContainsRune(i.ID, '：') ||
			strings.ContainsFunc(i.ID, unicode.IsSpace) || strings.ContainsFunc(i.ID, unicode.IsControl) {
			return false
		}
	}
	return true
}

func (j *runner) version(t task.Snapshot) gate.Key {
	return gate.Key{Segment: j.Gate.Segment, Contract: j.Gate.Contract, Code: t.Code, Table: t.Table}
}

// 核对和申诉共用同一份证据和版本，检查和评审共用同一个检查号。
func (j *runner) jobKey() []string {
	g := j.Gate
	var key gate.Key
	var id string
	switch j.Stage {
	case "check", "review":
		key, id = g.Check.Key, task.Num(g.Check.N)
	case "verify":
		key, id = *j.DisputeKey, j.Dispute.Key()
	case "appeal":
		key, id = *j.DisputeKey, task.Num(g.Wait.ID)
	}
	// 登记键也会传给组长，不能把整张用例表放进命令行。
	table := fmt.Sprintf("%x", sha256.Sum256([]byte(key.Table)))
	return []string{task.Num(key.Segment), task.Num(key.Contract), key.Code, table, id}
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
		j.result("铺检查副本", err)
		return
	}
	j.result("铺检查副本", nil)
	task.Mk(out)
	env := append(hook.CleanEnv(), "FW_HOME="+task.Home, "FW_TASK="+task.ID, "FW_SEGMENT="+task.Num(g.Segment), "FW_CONTRACT="+task.Num(g.Contract), "FW_TREE="+t.Code, "FW_CASES="+tree+"/.fw/cases.json", "FW_OUT="+out)
	if s.Stage == "verify" || s.Stage == "appeal" {
		env = append(env, "FW_ISSUE="+s.Dispute.Issue, "FW_EVIDENCE="+s.Dispute.Evidence)
	}
	j.job = proc.Start(s.Stage, cmd, tree, out, env, j.jobKey()...)
}

func (j *runner) cancel() {
	if tree := j.releaseJob(); tree != "" {
		removeTree(tree)
	}
}

func (j *runner) releaseJob() string {
	job := j.job
	if job == nil {
		return ""
	}
	if err := job.Stop(time.Now().Add(proc.ExitWait)); err != nil {
		j.report("jobs", err)
		if !j.Stopped && j.mailOp != "stop" && allReadIO(err) {
			return ""
		}
	} else if job.Kind != "queue" {
		j.job = nil
		return filepath.Join(filepath.Dir(job.Out), "tree")
	}
	j.job = nil
	return ""
}

// 先读结果，复核版本后再收。复核中断时，完成的任务留在原处，下一眼不用重跑。
func (j *runner) completed() *facts {
	job := j.job
	if job == nil || job.Kind == "queue" || j.Turn != "" || !job.Done() {
		return nil
	}
	ok, err := job.Result()
	var d facts
	if ok {
		var r result
		path := job.Out + "/result.json"
		err = task.Try(func() {
			if !task.ReadInput(path, &r) || !r.valid(job.Kind) {
				task.Check(fmt.Errorf("%s：%s 结果缺失、字段无效或编号重复", path, job.Kind))
			}
			d.Result = &r
		})
	}
	if task.ReadIO(err) {
		task.Check(err)
	}
	if err != nil && !os.IsNotExist(err) {
		d.Problem = err.Error()
	}
	return &d
}

func (j *runner) currentJob(t task.Snapshot) bool {
	job := j.job
	if job.Kind != "queue" {
		return job.Kind == j.Stage && j.active(t) && job.Matches(j.jobKey()...)
	}
	if !hook.Pending(j.State) {
		return false
	}
	r := j.seat("dev", j.Gate.Launch)
	return r.Alive() && job.Matches(hook.QueueKey(j.State, r)...)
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
		return g.Check != nil && g.Check.Key == j.version(t)
	case "appeal":
		return g.Wait != nil && g.Wait.Kind == "appeal" && j.sameEvidence(t)
	case "verify":
		return j.pendingDispute() && (g.Wait == nil || g.Wait.Kind == "question") && j.sameEvidence(t)
	}
	return false
}

func (j *runner) sameEvidence(t task.Snapshot) bool {
	return j.DisputeKey != nil && *j.DisputeKey == j.version(t)
}

// 每次检查独占一个目录。保留结果和日志，只删能用 Git 重建的副本。
func removeTree(path string) {
	task.Point("remove")
	task.Must(task.RemoveAll(path))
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

func allReadIO(err error) bool {
	if u, ok := err.(interface{ Unwrap() []error }); ok {
		for _, e := range u.Unwrap() {
			if e != nil && !allReadIO(e) {
				return false
			}
		}
		return true
	}
	return task.ReadIO(err)
}

func (j *runner) report(kind string, err error) {
	if err = cleanupFailure(err); err == nil {
		if !j.Stopped && j.mailOp != "stop" {
			j.result("清理 "+kind, nil)
		}
		return
	}
	if !task.Current() {
		return
	}
	if !j.Stopped && j.mailOp != "stop" && allReadIO(err) {
		j.result("清理 "+kind, err)
		return
	}
	msg := err.Error()
	if j.Cleanup {
		msg = j.Problem + "\n" + msg
	}
	j.record("cleanup", facts{ID: kind, Problem: msg})
}

func (j *runner) retrySweep() bool {
	end := time.Now().Add(proc.ExitWait)
	if r := j.issues["清理 jobs"]; r.count > 0 && time.Since(r.since) >= task.ReadGap {
		j.report("jobs", proc.StopJobs(j.job, end))
	}
	if r := j.issues["清理 seat"]; r.count > 0 && time.Since(r.since) >= task.ReadGap {
		var err error
		for _, role := range []string{"dev", "plan"} {
			err = errors.Join(err, proc.GroupFree(role, false, end))
		}
		j.report("seat", err)
	}
	return j.issues["清理 jobs"].count == 0 && j.issues["清理 seat"].count == 0
}

const stopWait = 8 * time.Second

func leftoverCopies(left ...string) string {
	if left == nil {
		left, _ = fs.Glob(task.FS(task.Dir+"rounds"), "*/*/tree")
		for i, p := range left {
			left[i] = "rounds/" + p
		}
	}
	if len(left) == 0 {
		return ""
	}
	return "旧检查副本还没删完：" + strings.Join(left, "；") + "。请再执行 " + task.Ctl("stop", task.ID, task.Home)
}

func removeCopies(end time.Time, status *proc.Judge) string {
	paths, _ := fs.Glob(task.FS(task.Dir+"rounds"), "*/*/tree")
	var left []string
	for _, p := range paths {
		p = "rounds/" + p
		if task.Orphaned() {
			break
		}
		if !end.IsZero() && !time.Now().Before(end) {
			left = append(left, p)
			continue
		}
		if status != nil {
			status.Enter("删除旧检查副本 " + p)
		}
		if err := proc.Protect(func() { removeTree(task.Dir + p) }); err != nil {
			left = append(left, p+"（"+err.Error()+"）")
		}
	}
	if len(left) == 0 {
		return ""
	}
	return leftoverCopies(left...)
}

func (j *runner) recoverGroups() {
	var end time.Time
	if j.Stopped {
		end = time.Now().Add(stopWait)
		j.report("jobs", task.RetryRead(end, func() error { return proc.StopJobs(j.job, end) }))
		j.job = nil
		// 先把信号发完，删副本不能占掉后面座位的清理时间。
		if j.sweep(true, end) {
			v, m := tryMail("stop", end, nil, nil)
			if task.Orphaned() {
				return
			}
			j.record("stopped", mailTrouble{m, v}.facts())
			// 重放停止时还没认领窗格。回收不是收组的前提。
			task.Try(func() {
				h := j.h
				if h == nil {
					h = host.Load()
				}
				h.Collect(true)
			})
		}
	} else {
		sweepEnd := time.Now().Add(proc.ExitWait)
		jobs, seat := proc.Sweep(sweepEnd)
		retrySeats := slices.Contains(j.Held, "seat") && j.Mailbox == ""
		j.report("seat", seat)
		j.report("jobs", jobs)
		if retrySeats {
			j.sweepRoles(false, sweepEnd)
		}
	}
	if j.Cleanup || task.Orphaned() {
		return
	}
	removeCopies(end, j.status)
}
