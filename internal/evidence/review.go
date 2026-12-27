package evidence

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"sort"
	"strings"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/converge"
)

// Book belongs to one segment of one version of the agreement. Review
// produces a new value. Only the matching job.result event may adopt it.
type Book struct {
	Page, Candidate string
	Segment         int
	Ledger          *converge.Ledger
	Regressions     map[string]Regression
	Advice          []converge.Advice
}
type Regression struct {
	Tree  string
	Names []string
}

func (s Suite) NewBook() Book {
	return Book{Page: s.Page.Hash, Segment: s.Segment, Ledger: converge.NewLedger(converge.Scope{Artifact: "code"}, converge.Options{Main: converge.KindCode}), Regressions: map[string]Regression{}}
}

type Review struct {
	Suite
	Prior                  Book
	Candidate              string
	Changes                converge.Changes
	Restore                func(tree string) (string, error)
	Screenshots, Collected map[string]bool
}
type eval struct {
	*Review
	ctx    context.Context
	fault  error
	repros map[string][]string
}

func (e *eval) ReadFile(name string) ([]byte, error) {
	if !agreement.Local(name) {
		return nil, fs.ErrNotExist
	}
	b, err := Read(e.Source, name, OutputLimit)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		var p *os.PathError
		if !errors.As(err, &p) || !errors.Is(p.Err, fs.ErrInvalid) {
			e.fault = err
		}
	}
	return b, err
}

func (s Suite) Index() (*converge.Contract, string) {
	p := converge.Packet{ID: fmt.Sprintf("S%d", s.Segment), WritePaths: s.Page.Scope}
	for _, a := range s.Page.ForSegment(s.Segment) {
		judge := converge.JudgeReview
		if a.Kind == agreement.Human {
			judge = converge.JudgeUser
		}
		if a.Kind == agreement.Check {
			judge = converge.JudgeCheck
		}
		for _, id := range a.Requirements {
			if !slices.Contains(p.Requirements, id) {
				p.Requirements = append(p.Requirements, id)
			}
		}
		p.Criteria = append(p.Criteria, converge.PacketCriterion{ID: a.ID, Judge: judge, Covers: a.Requirements, Cmd: a.Text})
		for _, c := range a.Cases {
			p.Criteria = append(p.Criteria, converge.PacketCriterion{ID: c.ID, Judge: judge, Covers: a.Requirements, Cmd: a.Text})
		}
	}
	return &converge.Contract{Packets: []converge.Packet{p}, NonGoals: s.Page.NonGoals, ContractPaths: []string{".fw/", "project.toml"}}, p.ID
}
func (e *eval) allowed(cmd string) bool {
	return slices.ContainsFunc(e.Page.ForSegment(e.Segment), func(a agreement.Criterion) bool { return a.Kind == agreement.Check && a.Text == cmd })
}
func (e *eval) run(tree, cmd string, prep Prepare) (Result, bool) {
	c, ok := e.Project.Lookup(cmd)
	if !ok || !e.allowed(cmd) {
		return Result{}, false
	}
	r, err := e.Lab.Run(e.ctx, tree, c, prep)
	if err != nil && !errors.Is(err, badPatch) {
		e.fault = err
	}
	return r, err == nil
}
func (e *eval) clean(cmd string) (converge.Baseline, Tests) {
	r, ok := e.run(e.Source, cmd, nil)
	b := converge.Baseline{Ran: ok, Passed: ok && r.Passed(), Output: excerpt(r.Output, 960)}
	if !b.Holds() && e.fault == nil {
		e.fault = fmt.Errorf("未改动候选无法通过复核 %s %s", cmd, b.Output)
	}
	return b, r.Tests
}

func (e *eval) repro(r converge.Repro) converge.ReproResult {
	base, known := e.clean(r.Cmd)
	result := converge.ReproResult{Baseline: base}
	if !base.Holds() {
		return result
	}
	run, ok := e.run(e.Source, r.Cmd, func(work string) error {
		for _, f := range r.Files {
			if !e.Project.Test(f.Path) || !agreement.Matches(e.Page.Scope, f.Path) || agreement.Matches(e.Project.Paths.Protected, f.Path) {
				return badPatch
			}
			if err := put(work, f.Path, []byte(f.Content), true); err != nil {
				if errors.Is(err, fs.ErrExist) {
					return badPatch
				}
				return err
			}
		}
		return nil
	})
	result.Ran = ok
	if !ok || run.Exit == 0 {
		return result
	}
	var names []string
	for name, x := range run.Tests {
		if _, old := known[name]; old || x.Outcome != Failed {
			continue
		}
		if slices.ContainsFunc(r.Files, func(f converge.File) bool {
			return x.File == f.Path || x.File == "" && strings.Contains(f.Content, strings.SplitN(name, "/", 2)[0])
		}) {
			names = append(names, name)
		}
	}
	// A compiler or import error is not a demonstrated defect.
	if len(names) > 0 {
		sort.Strings(names)
		e.repros[fingerprint(r)] = names
		result.Failed = true
	}
	return result
}

func (e *eval) mutation(m converge.Mutation) converge.MutationResult {
	base, known := e.clean(m.Cmd)
	result := converge.MutationResult{Baseline: base}
	if !base.Holds() {
		return result
	}
	run, ok := e.run(e.Source, m.Cmd, e.patch(e.ctx, m.Patch))
	result.Applied, result.Ran = ok, ok
	if !ok {
		return result
	}
	result.Passed = run.Passed()
	// Removing tests or silently disabling discovery isn't a caught mutant.
	// It also cannot prove that otherwise executed tests are inadequate.
	for name, x := range known {
		if x.Outcome == Pass && run.Tests[name].Outcome != Pass && run.Tests[name].Outcome != Failed {
			result.Ran = false
		}
	}
	return result
}

func (e *eval) kept(id string, r converge.Repro) converge.Baseline {
	previous, ok := e.Prior.Regressions[id]
	if !ok || len(previous.Names) == 0 || e.Restore == nil {
		return converge.Baseline{Output: "缺少旧候选或测试名"}
	}
	miss := func(note string) converge.Baseline { return converge.Baseline{Ran: true, Output: note} }
	old, err := e.Restore(previous.Tree)
	if err != nil {
		e.fault = err
		return converge.Baseline{Output: err.Error()}
	}
	var files []converge.File
	for _, f := range r.Files {
		if !e.Project.Test(f.Path) {
			return miss("需要原来的测试路径 " + f.Path)
		}
		b, err := e.ReadFile(f.Path)
		if err != nil {
			return miss("缺少必须保留的复现文件 " + f.Path)
		}
		files = append(files, converge.File{Path: f.Path, Content: string(b)})
	}
	// First require a real pass in this candidate. Never inject the original
	// repro into a tree where the developer now owns a file at that name.
	now, ok := e.run(e.Source, r.Cmd, nil)
	if !ok {
		return converge.Baseline{Output: "无法重跑复现"}
	}
	if !now.Passed() {
		return miss("回归检查还没有通过")
	}
	for _, name := range previous.Names {
		if now.Tests[name].Outcome != Pass {
			return miss("缺少回归测试的通过记录 " + name)
		}
	}
	before, ok := e.run(old, r.Cmd, func(work string) error {
		for _, f := range files {
			if err := put(work, f.Path, []byte(f.Content), true); err != nil {
				return err
			}
		}
		return nil
	})
	if !ok {
		return converge.Baseline{Output: "无法在原候选上复核新测试"}
	}
	for _, name := range previous.Names {
		if before.Exit == 0 || before.Tests[name].Outcome != Failed {
			return miss("回归测试没有在发现问题的那一版重现失败 " + name)
		}
	}
	return converge.Baseline{Ran: true, Passed: true}
}
func (e *eval) admit() converge.AdmitContext {
	index, scope := e.Index()
	return converge.AdmitContext{Contract: index, Scope: scope, Repo: e,
		IsTestPath: e.Project.Test, IsCheckPath: e.Project.Test, IsEngineData: agreement.Reserved,
		IsAllowedCheck: e.allowed, RunKept: e.kept, RunRepro: e.repro, RunMutation: e.mutation,
		Screenshots: e.Screenshots, CollectedFiles: e.Collected,
		RunReadOnly: func(cmd string) converge.ReadOnlyRun {
			if !e.allowed(cmd) {
				return converge.ReadOnlyRun{}
			}
			r, ok := e.run(e.Source, cmd, nil)
			return converge.ReadOnlyRun{Listed: true, Ran: ok, Hash: agreement.Digest(r.Output), Output: excerpt(r.Output, 960)}
		}}
}
func (r Review) Judge(ctx context.Context, receipt converge.ReviewReceipt) (Book, converge.ReviewResult, error) {
	var next Book
	var result converge.ReviewResult
	if r.Prior.Page != r.Page.Hash || r.Prior.Segment != r.Segment || r.Prior.Ledger == nil || receipt.Round != r.Prior.Ledger.ReviewCount()+1 || r.Candidate == "" {
		return next, result, errors.New("评审轮数、约定或候选不符")
	}
	if err := r.Page.CheckProject(r.Project); err != nil {
		return next, result, err
	}
	src, err := json.Marshal(r.Prior)
	if err != nil {
		return next, result, err
	}
	if err = json.Unmarshal(src, &next); err != nil {
		return next, result, err
	}
	e := eval{Review: &r, ctx: ctx, repros: map[string][]string{}}
	changes := map[string]converge.Changes{converge.KindCode: r.Changes, converge.KindContract: r.Changes}
	result = next.Ledger.Review(converge.ReviewInput{Receipt: receipt, Context: e.admit(), Changes: changes, CandidateID: r.Candidate})
	switch {
	case e.fault != nil:
		return r.Prior, result, e.fault
	case result.Error != "":
		return r.Prior, result, errors.New(result.Error)
	case len(result.Unverifiable) > 0:
		return r.Prior, result, fmt.Errorf("无法核对评审意见 %s", result.Unverifiable[0].Output)
	case result.Returned:
		return r.Prior, result, nil
	}
	next.Candidate = r.Candidate
	next.Advice = append(next.Advice, result.Advice...)
	for _, n := range result.New {
		f := n.Finding
		if f.Repro == nil || !n.Admission.Admitted || !(n.Admission.ReproKept || n.Admission.Via == converge.ViaRepro) {
			continue
		}
		names := e.repros[fingerprint(*f.Repro)]
		if len(names) == 0 {
			return r.Prior, result, errors.New("复现缺少失败测试名")
		}
		if next.Regressions == nil {
			next.Regressions = map[string]Regression{}
		}
		next.Regressions[f.ID] = Regression{Tree: r.Candidate, Names: names}
	}
	return next, result, nil
}
