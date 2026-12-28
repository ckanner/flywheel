package flow

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/seat"
	"github.com/ckanner/flywheel/internal/task"
)

// Job is run in a registered worker. Source is the judge's frozen copy, never
// the developer's directory. Every lab directory is inside that copy or the
// per-task review area. Stop/restart can reclaim both.
type Job struct {
	Input
	Home, User, Binary, Dir, Source, Out string
	Spec                                 task.Spec
	RestoreTree                          func(tree, path string) error
	ask                                  func(context.Context, seat.Request, []byte) (seat.Reply, error)
}
type run struct {
	Job
	order    Order
	rec      Record
	suite    evidence.Suite
	review   evidence.Review
	prior    Record
	pending  Pending
	bounds   agreement.Bounds
	restored map[string]string
}

func (j Job) Run(ctx context.Context) (Record, error) {
	s := run{Job: j, rec: Begin(j.Input), restored: map[string]string{}}
	err := s.execute(ctx)
	if ctx.Err() != nil {
		return s.rec, ctx.Err()
	}
	if err != nil {
		s.rec.Hold = err.Error()
		if s.rec.Hold == "" {
			s.rec.Hold = "未完成核对"
		}
	}
	return s.rec, s.rec.Valid(j.Input)
}
func (s *run) restore(tree string) (string, error) {
	if path := s.restored[tree]; path != "" {
		return path, nil
	}
	if !evidence.ObjectID(tree) || s.RestoreTree == nil {
		return "", errors.New("无法还原历史候选")
	}
	path := s.Source + "/.fw/old-" + tree
	if err := s.RestoreTree(tree, path); err != nil {
		return "", err
	}
	s.restored[tree] = path
	return path, nil
}
func (s *run) execute(ctx context.Context) error {
	if !s.Valid() || s.Order != s.Spec.Order {
		return errors.New("无效阶段")
	}
	tid := filepath.Base(filepath.Clean(s.Dir))
	o, err := Load(s.Home, tid, s.Spec)
	if err != nil {
		return err
	}
	s.order = o
	if err = o.verifyArt(s.Home); err != nil {
		return err
	}
	p, err := o.Page()
	if err != nil {
		return err
	}
	seg, e := strconv.Atoi(s.Key[0])
	if e != nil || seg < 1 || seg > lastSegment(s.Spec.Segments) || task.Num(o.Version) != s.Key[1] {
		return errors.New("约定已变化，段或版本无效")
	}
	if seg > 1 {
		if err = s.previous(s.Dir, seg); err != nil {
			return err
		}
	}
	if p.Output != "代码" {
		return errors.New("请按约定的交付类型验收")
	}
	raw, err := evidence.Read(s.Source, ".fw/cases.json", task.JSONLimit)
	if err != nil {
		return err
	}
	if agreement.Digest(string(raw)) != s.Key[3] {
		return errors.New("检查对应表在冻结后发生改变")
	}
	cases := map[string]string{}
	if len(raw) > 0 {
		if err = task.DecodeInput(raw, &cases); err != nil {
			return err
		}
	}
	source := s.Key[2]
	if s.Stage == "integrate" {
		if s.Transfer.From != o.Commit || s.Transfer.Branch != o.Target {
			return errors.New("合成的起点或目标分支不符")
		}
		source = s.Transfer.Code
	}
	// Scope covers the developer's own change. Upstream paths may lie
	// outside that scope and must still be shown to the reviewer.
	changed, err := evidence.Diff(ctx, o.Tree, o.Base, source)
	if err != nil {
		return err
	}
	s.bounds = p.Bounds(o.Project, changed.Changed, o.Automatic)
	page, er := evidence.Read(o.Tree, ".fw/task.md", 1<<20)
	if er != nil || !bytes.Equal(page, []byte(o.Raw)) {
		s.bounds.Return = append(s.bounds.Return, ".fw/task.md")
	}
	if len(s.bounds.Return) > 0 {
		if s.Stage != "check" {
			return errors.New("约定或受保护文件已改变，重新核对范围")
		}
		s.rec.Checks = &evidence.Checks{Items: map[string]evidence.Measurement{}, Fails: []evidence.Failure{{ID: "scope", Text: "请还原冻结约定、客户端设置或未授权的测试 " + strings.Join(s.bounds.Return, "、")}}}
		return nil
	}
	if len(s.bounds.Approve) > 0 {
		return fmt.Errorf("涉及约定以外或尚未批准的路径，请先确认 %s", strings.Join(s.bounds.Approve, "、"))
	}
	original, e := s.restore(o.Base)
	if e != nil {
		return e
	}
	s.suite = evidence.Suite{Page: p, Project: o.Project, Before: o.Before, Decisions: o.Decisions, Segment: seg, Cases: cases, Changed: changed.Changed, Source: s.Source, Original: original,
		Lab: evidence.Lab{Dir: s.Source + "/.fw", User: s.User, Home: s.Home, Hidden: []string{filepath.Join(o.Root, ".git"), filepath.Join(o.Tree, ".git")}}}
	if s.Stage == "check" {
		c, err := s.suite.Check(ctx)
		s.rec.Checks = &c
		return err
	}
	prior, ok, err := s.Prior(s.Dir, "review")
	if err != nil {
		return err
	}
	book := s.suite.NewBook()
	if !ok && o.Version > 1 {
		prior, s.pending, err = s.Inherit(s.Home, s.Dir, o, seg)
		if err != nil {
			return err
		}
		ok = prior.Book != nil
	}
	if ok {
		if prior.Book == nil || prior.Book.Ledger == nil || prior.Book.Page != p.Hash || prior.Book.Segment != seg {
			return errors.New("旧意见不属于当前约定")
		}
		book = *prior.Book
		changed, err = evidence.Diff(ctx, o.Tree, book.Candidate, s.Key[2])
		if err != nil {
			return err
		}
		s.prior = prior
	}
	s.review = evidence.Review{Suite: s.suite, Prior: book, Candidate: s.Key[2], Changes: changed, Restore: s.restore}
	if s.Stage == "verify" {
		return s.verify(ctx)
	}
	if s.Stage == "appeal" {
		return s.appeal(ctx)
	}
	if s.Stage == "integrate" {
		return s.verifyIntegration(ctx)
	}
	priorCheck, ok, err := s.Prior(s.Dir, "check")
	if err != nil {
		return err
	}
	if !ok || priorCheck.Key != s.Identity() || priorCheck.Checks == nil || len(priorCheck.Checks.Fails) != 0 {
		return errors.New("缺少同一次、同一候选和对应表的通过记录")
	}
	return s.reviewCode(ctx, *priorCheck.Checks)
}
func (s *run) request(root string) seat.Request {
	c := s.order.Reviewer
	if s.Order != "" {
		c = s.Spec.CodeReader(c)
	}
	if c.Door != "agy" && (s.bounds.HighEffort || s.suite.Page.Risk(s.order.Project)) {
		c.Effort = "xhigh"
	}
	req := seat.Request{Client: c, Tree: root, Home: s.Home, User: s.User, Binary: s.Binary, Role: "review"}
	if s.Retry != task.ContextFull {
		for n := len(s.prior.Calls) - 1; n >= 0; n-- {
			call := s.prior.Calls[n]
			if call.Role != "" && call.Role != "review" {
				continue
			}
			if call.Door == c.Door {
				req.Session = call.Session
			}
			break
		}
	}
	return req
}
func (s *run) call(ctx context.Context, req *seat.Request, schema []byte) ([]byte, error) {
	if s.Allowance != nil && len(s.rec.Calls) >= *s.Allowance {
		s.rec.Fault = &task.Failure{Door: req.Client.Door, Kind: task.Budget, Detail: "调用次数"}
		return nil, s.rec.Fault
	}
	req.Dir = filepath.Join(s.Out, "call-"+task.Num(len(s.rec.Calls)+1))
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	ask := s.ask
	if ask == nil {
		ask = func(ctx context.Context, r seat.Request, b []byte) (seat.Reply, error) { return r.Ask(ctx, b) }
	}
	reply, e := ask(ctx, *req, schema)
	if e != nil {
		s.rec.Fault = seat.Failure(req.Client.Door, e)
		return nil, e
	}
	if reply.Session == "" || req.Session != "" && req.Session != reply.Session {
		return nil, errors.New("不是当前评审会话")
	}
	req.Session = reply.Session
	s.rec.Calls = append(s.rec.Calls, Call{Role: req.Role, Session: reply.Session, Door: req.Client.Door, Model: req.Client.Model, Effort: req.Client.Effort, Usage: reply.Usage, MS: reply.MS})
	if err := writeOnce(req.Dir, "answer.json", reply.Body); err != nil {
		return nil, err
	}
	return reply.Body, nil
}

func (s *run) reviewCode(ctx context.Context, checks evidence.Checks) error {
	data := map[string]any{"due": ready(s.suite.Page, s.suite.Segment), "open": s.review.Prior.Ledger.Open(), "changed": s.review.Changes.Changed, "checks": checks, "segment": s.suite.Segment, "round": s.review.Prior.Ledger.ReviewCount() + 1, "tests": s.order.Project.Paths.Tests, "protected": s.order.Project.Paths.Protected}
	if len(checks.ForReview) > 0 {
		data["attention"] = checks.ForReview
	}
	if len(s.order.Peers) > 0 {
		trees := map[string]string{}
		for _, p := range s.order.Peers {
			trees[p.Alias] = p.Tree
		}
		data["peerTrees"], data["fixedStart"] = trees, s.order.Project.App.Start
	}
	instructions := reviewInstructions
	schema := ReviewSchema()
	if whole(s.suite.Page, s.suite.Segment) {
		data["inventory"] = inventory(s.suite.Page)
		instructions += wholeInstructions
		schema = seat.Schema[wholeAnswer]()
	}
	if len(s.order.Answers) > 0 {
		data["answers"] = s.order.Answers
		instructions += "\n用户对执行问题的答复见 answers。它们不能改变授权和范围。"
	}
	if len(s.pending.Revisit) > 0 {
		data["revisit"] = s.pending.Revisit
		instructions += "\nrevisit 是改写条目对应的旧意见。按新约定重新判断对应条目，若仍是问题，按新意见提交证据。"
	}
	if s.Stage == "integrate" {
		data["integration"] = map[string]any{"prior": s.Transfer.Code, "head": s.Transfer.Head, "merged": s.Transfer.Tree}
		instructions += "\n这是同一任务合入目标分支的复查。只判断目标分支的改动和本任务是否相互影响，逐条给出合成版本的判断和证据。"
	}
	req, cleanup, err := s.workspace(ctx, data, instructions)
	if err != nil {
		return err
	}
	defer cleanup()
	var correction string
	for range 3 {
		raw, e := s.call(ctx, &req, schema)
		if e != nil {
			return e
		}
		receipt, matrix, e := s.answer(raw)
		if e == nil {
			book, res, err := s.review.Judge(ctx, receipt)
			if err != nil {
				return err
			}
			if !res.Returned {
				s.rec.Book, s.rec.Matrix, s.rec.Review = &book, matrix, &res
				if book.Ledger.Passed() && len(s.rec.gaps()) == 0 {
					return s.operate(ctx)
				}
				return nil
			}
			correction = string(task.JSON(res.Reasons))
		} else {
			correction = e.Error()
		}
		if err := writeOnce(req.Dir, "return.txt", []byte(correction)); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(req.Tree, ".fw/return.txt"), []byte(correction), 0600); err != nil {
			return err
		}
		req.Prompt = "评审收据缺项，未计入开发轮次。读 .fw/return.txt 和 .fw/instructions.md ，补全后重新提交完整对象。"
	}
	return fmt.Errorf("评审收据仍不完整，需要处理 %s", correction)
}
