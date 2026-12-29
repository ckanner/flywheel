package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/ckanner/flywheel/internal/flow"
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

func (r result) valid(stage string) bool { return r.check(stage) == nil }

func (r result) check(stage string) error {
	switch stage {
	case "verify":
		if r.Fails != nil || r.Open != nil || r.Kept != nil {
			return errors.New("包含不应有的字段")
		}
		if !slices.Contains([]string{"成立", "不成立", "核对不了"}, r.Proof) {
			return errors.New("缺少有效的 proof")
		}
		return nil
	case "appeal":
		if r.Fails != nil || r.Open != nil || r.Proof != "" {
			return errors.New("包含不应有的字段")
		}
		if r.Kept == nil {
			return errors.New("缺少 kept")
		}
		return nil
	case "check":
		if r.Fails == nil {
			return errors.New("缺少 fails")
		}
		if r.Open != nil || r.Kept != nil || r.Proof != "" {
			return errors.New("包含不应有的字段")
		}
	case "review":
		if r.Open == nil {
			return errors.New("缺少 open")
		}
		if r.Fails != nil || r.Kept != nil || r.Proof != "" {
			return errors.New("包含不应有的字段")
		}
	default:
		return fmt.Errorf("未知阶段 %s", stage)
	}
	seen := map[string]bool{}
	for idx, i := range slices.Concat(r.Fails, r.Open) {
		if i.ID == "" {
			return fmt.Errorf("第 %d 条缺少 id", idx+1)
		}
		if seen[i.ID] {
			return fmt.Errorf("编号 %s 重复", i.ID)
		}
		seen[i.ID] = true
		if strings.TrimSpace(i.Text) == "" {
			return fmt.Errorf("编号 %s 缺少 text", i.ID)
		}
		// 编号原样占信里的一格，不能含分隔符或换行。
		if strings.ContainsRune(i.ID, '：') ||
			strings.ContainsFunc(i.ID, unicode.IsSpace) || strings.ContainsFunc(i.ID, unicode.IsControl) {
			return fmt.Errorf("编号 %q 含空白、控制字符或全角冒号", i.ID)
		}
	}
	return nil
}

func checkVersionKey(k gate.Key) string {
	table := fmt.Sprintf("%x", sha256.Sum256([]byte(k.Table)))
	return fmt.Sprintf("%d:%d:%s:%s", k.Segment, k.Contract, k.Code, table)
}

func disputeProgressID(s *task.State) string {
	if s.DisputeFile != nil {
		return s.DisputeFile.String()
	}
	return s.Dispute.ID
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
	case "integrate":
		key, id = *g.Wait.Key, j.Delivery.Head
		key.Code = j.Delivery.Tree
	case "check", "review":
		key, id = g.Check.Key, task.Num(g.Check.N)
		if j.Stage == "review" && j.OpenReview > 0 {
			// A resumed worker has a new job generation. The checked
			// submission retains its original, independently verified key.
			id = task.Num(j.OpenReview)
		}
	case "verify":
		id = j.Dispute.ID
		if j.DisputeFile != nil {
			id = j.DisputeFile.String()
		}
		key = *j.DisputeKey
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
	case "integrate":
		t.Code, n = s.Delivery.Tree, g.Wait.ID
	case "check":
		n, cmd = g.Check.N, c.Check
	case "review":
		n, cmd = g.Check.N, c.Review
	case "appeal":
		n, cmd = g.Wait.ID, c.Appeal
	}
	dir := task.Dir + "rounds/" + task.Num(n) + "/" + s.Stage + "-" + task.Token()
	tree, out := dir+"/tree", dir+"/out"
	// 暂停等请求会用 panic 中断只读命令。交给进程组之前，这一份仍由铺副本的人负责。
	handed := false
	defer func() {
		if !handed {
			removeTree(tree)
		}
	}()
	freeze := t.FreezeForCheck
	if s.Stage == "integrate" {
		freeze = t.FreezeIntegrated
	}
	if err := freeze(tree); err != nil {
		if task.ReadIssue(err) {
			// 每一眼的副本名都不同，同一次检查不能因此永远只有第一次失败。
			j.result("铺检查副本", &os.PathError{Op: "铺" + s.Stage + "副本", Path: task.Dir + "rounds/", Err: err})
		} else {
			m := nowMoment()
			j.record("unreadable", facts{ID: err.Error(), Moment: &m})
		}
		return
	}
	j.result("铺检查副本", nil)
	task.Mk(out)
	env := append(hook.CleanEnv(c.Order != ""), "FW_HOME="+task.Home, "FW_TASK="+task.ID, "FW_SEGMENT="+task.Num(g.Segment), "FW_CONTRACT="+task.Num(g.Contract), "FW_TREE="+t.Code, "FW_CASES="+tree+"/.fw/cases.json", "FW_OUT="+out)
	if c.Order != "" {
		i := j.flowInput()
		if !i.Valid() {
			task.Check(errors.New("检查任务身份无效"))
		}
		task.Save(out+"/input.json", i)
		cmd = []string{task.Self, "stage", task.ID, s.Stage, i.Identity()}
		env = j.callEnv(env)
	} else if s.Stage == "verify" || s.Stage == "appeal" {
		env = append(env, "FW_ISSUE="+s.Dispute.Issue, "FW_EVIDENCE="+s.Dispute.Evidence)
	}
	handed = true
	j.job = proc.Start(s.Stage, cmd, tree, out, env, j.jobKey()...)
}

func (j *runner) cancel() {
	if tree := j.releaseJob(); tree != "" {
		removeTree(tree)
	}
}

func (j *runner) releaseJob() string {
	job := j.job
	j.job = nil
	if job != nil {
		if err := job.Stop(time.Now().Add(proc.ExitWait)); err != nil {
			if task.ReadIssue(err) {
				m := nowMoment()
				j.record("unreadable", facts{ID: err.Error(), Moment: &m})
			} else {
				j.report("jobs", err)
				j.lateCleanup, _ = err.(*proc.PendingCleanup)
			}
		} else if job.Kind != "queue" {
			usesCopy := job.Kind == "draft" || job.Kind == "part" ||
				task.Config.Inquiry != nil && (job.Kind == "inspect" || job.Kind == "report" || job.Kind == "report-review") ||
				task.Config.Order != "" && (job.Kind == "review" || job.Kind == "appeal" || job.Kind == "integrate")
			if usesCopy && !task.Orphaned() {
				j.report("jobs", flow.CleanReview(task.Home, task.ID, task.Instance()))
			}
			return filepath.Join(filepath.Dir(job.Out), "tree")
		}
	}
	return ""
}

// Stop 的答复有期限。清组稍后才查明原因时，只给原暂停补一次说明。
func (j *runner) checkLateCleanup() {
	if j.lateCleanup == nil {
		return
	}
	if j.Cleanup && !j.Stopped && slices.Contains(j.Held, "jobs") {
		ready, err := j.lateCleanup.Poll()
		if !ready {
			return
		}
		j.report("jobs", err)
	}
	j.lateCleanup = nil
}

// 先读结果，复核版本后再收。复核中断时，完成的任务留在原处，下一眼不用重跑。
func (j *runner) completed() *facts {
	job := j.job
	if job == nil || job.Kind == "queue" || j.Turn != "" || !job.Done() {
		return nil
	}
	ok, err := job.Result()
	var d facts
	d.Output = strings.TrimPrefix(job.Out, task.Dir)
	if ok && task.Config.Order != "" {
		err = task.Try(func() { task.Check(j.readReceipt(&d, job.Out)) })
	} else if ok {
		var r result
		path := job.Out + "/result.json"
		err = task.Try(func() {
			if !task.ReadInput(path, &r) {
				task.Check(fmt.Errorf("%s：%s 结果缺失", path, job.Kind))
			}
			if e := r.check(job.Kind); e != nil {
				task.Check(fmt.Errorf("%s：%s 结果无效：%w", path, job.Kind, e))
			}
			d.Result = &r
		})
	}
	if task.ReadIssue(err) {
		task.Check(err)
	}
	if err != nil && !os.IsNotExist(err) {
		d.Problem = err.Error()
		d.WriteFail = job.WriteFailed()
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

func (j *runner) finish(r *result, readings []gate.Reading, w gate.Seen, at task.Moment) {
	s, g := j.State, j.Gate
	if r == nil {
		if s.Stage == "verify" {
			s.Proof = "核对不了"
			s.Stage = ""
			return
		}
		s.Failures++
		if s.Failures >= 2 {
			holdAt(s, "jobs", true, at)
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
				i.ID += "\x00" + checkIdentity(i, readings)
			}
			v = append(v, i.ID)
		}
		return v
	}
	switch s.Stage {
	case "verify":
		s.Proof = r.Proof
		s.MarkProgress("verify:" + disputeProgressID(s))
	case "appeal":
		if g.Wait != nil && g.Wait.Kind == "appeal" {
			id := disputeProgressID(s)
			g.AppealReply(g.Wait.ID, *r.Kept, w)
			s.MarkProgress("appeal:" + id)
		}
	case "check":
		if g.Check != nil {
			s.MarkProgress("check:" + checkVersionKey(g.Check.Key))
		}
		if len(r.Fails) == 0 {
			s.Stage = "review"
			return
		}
		g.Measured(g.Check.N, ids(r.Fails), readings)
	case "review":
		if g.Check != nil {
			s.MarkProgress("review:" + checkVersionKey(g.Check.Key))
		}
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
	case "integrate":
		return deliveryPage(j.State) && j.Delivery.Status == task.Integrating && *g.Wait.Key == j.version(t)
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
func removeTree(path string) { removeTreeBefore(path, time.Time{}) }

func removeTreeBefore(path string, end time.Time) {
	task.Point("remove")
	if end.IsZero() {
		task.Must(task.RemoveAll(path))
		return
	}
	task.Must(task.RemoveCopy(path, end))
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
	if err := cleanupFailure(err); err != nil && task.Current() {
		msg := err.Error()
		if j.Problem != "" {
			msg = j.Problem + "\n" + msg
		}
		m := nowMoment()
		j.record("cleanup", facts{ID: kind, Problem: msg, Moment: &m})
	}
}

const stopWait = 8 * time.Second

// A glob silently skips unreadable directories. Keep each uncertainty
// alongside known copies so a partial scan cannot report a clean stop.
func copiesInRound(round string) (paths []string, problem error) {
	jobs, err := task.ReadDir(task.Dir + round)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	for _, job := range jobs {
		if !job.IsDir() {
			continue
		}
		path := round + "/" + job.Name() + "/tree"
		if _, err := task.Lstat(task.Dir + path); err == nil {
			paths = append(paths, path)
		} else if !os.IsNotExist(err) {
			problem = errors.Join(problem, fmt.Errorf("%s：%w", path, err))
		}
	}
	return paths, problem
}

func copyInventory() (paths, unknown []string) {
	rounds, err := task.ReadDir(task.Dir + "rounds")
	if err != nil && !os.IsNotExist(err) {
		return nil, []string{"rounds（" + err.Error() + "）"}
	}
	for _, round := range rounds {
		if !round.IsDir() {
			continue
		}
		name := "rounds/" + round.Name()
		found, e := copiesInRound(name)
		paths = append(paths, found...)
		if e != nil {
			unknown = append(unknown, name+"（"+e.Error()+"）")
		}
	}
	return paths, unknown
}

func leftoverCopies() string {
	paths, unknown := copyInventory()
	return copyWarning(append(paths, unknown...))
}

func copyWarning(left []string) string {
	if len(left) == 0 {
		return ""
	}
	return "旧检查副本还没删完：" + strings.Join(left, "；") + "。请再执行 " + task.Ctl("stop", task.ID, task.Home)
}

func removeCopies(end time.Time, status *proc.Judge) string {
	paths, left := copyInventory()
	for _, p := range paths {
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
		if err := proc.Protect(func() { removeTreeBefore(task.Dir+p, end) }); err != nil {
			left = append(left, p+"（"+err.Error()+"）")
		}
	}
	// This also runs with the task lock after recovering a killed worker.
	if !task.Orphaned() && task.Current() && task.Instance() != "" && (end.IsZero() || time.Now().Before(end)) {
		if err := flow.CleanReview(task.Home, task.ID, task.Instance()); err != nil {
			left = append(left, err.Error())
		}
	}
	if len(left) == 0 {
		return ""
	}
	return copyWarning(left)
}

func (j *runner) sweepQueries(end time.Time) error {
	if err := proc.CheckOriginal(); err != nil {
		return err
	}
	return task.SweepQueries(end, func(msg string) {
		j.record("query.spared", facts{Problem: msg})
	})
}

func (j *runner) recoverGroups() string {
	// 重新按登记核对，旧收尾迟到的说明不能覆盖这一次。
	j.lateCleanup = nil
	var end time.Time
	if j.Stopped {
		end = time.Now().Add(stopWait)
		// The same inaccessible work mailbox is consulted before queries,
		// workers and each seat. Do not let their read retries consume the
		// time needed to signal the client and wait for its guard. Identity
		// checks still run at every boundary. tryMail has its own retries.
		defer task.RetryReads(end.Add(-proc.ExitWait))()
		j.report("jobs", j.sweepQueries(end))
		j.stopReminder(end)
		j.report("jobs", proc.StopJobs(j.job, end))
		j.job = nil
		// 先把信号发完，删副本不能占掉后面座位的清理时间。
		if j.sweep(true, end) {
			v, m := tryMail("stop", end, nil, nil)
			if task.Orphaned() {
				return ""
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
		defer task.RetryReads(sweepEnd)()
		queries := j.sweepQueries(sweepEnd)
		jobs, seat := proc.Sweep(sweepEnd)
		jobs = errors.Join(queries, jobs)
		if problem := errors.Join(jobs, seat); task.ReadIssue(problem) {
			m := nowMoment()
			j.record("unreadable", facts{ID: problem.Error(), Moment: &m})
			return problem.Error()
		}
		retrySeats := slices.Contains(j.Held, "seat") && j.Mailbox == ""
		j.report("seat", seat)
		j.report("jobs", jobs)
		if retrySeats {
			j.sweepRoles(false, sweepEnd)
		}
	}
	if j.Cleanup || task.Orphaned() {
		return j.Problem
	}
	removeCopies(end, j.status)
	if end.IsZero() {
		end = time.Now().Add(time.Second)
	}
	// 信箱没有放开时，不能再占剩下的停止期限去抢同一把锁。
	// 清旧信箱只是一眼。不能核对的保留、报给人，后面的仍要逐份核对。
	if j.Stopped && j.ReleaseWarning == "" || !j.Stopped && j.Mailbox == "" {
		task.PollReads()
		j.releasedNote = proc.Released(end)
	}
	if j.releasedNote != "" {
		j.publish()
	}
	return ""
}
