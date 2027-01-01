package evidence

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/ckanner/flywheel/internal/agreement"
)

type Failure struct{ ID, Text string }
type Measurement struct {
	Grade          *Grade `json:",omitempty"`
	OK             bool
	Exit           int
	Digest, Detail string
	Failures       map[string]string
	Missed         []string `json:",omitempty"`
	Samples        []float64
	Mean, Spread   float64
}

func summary(samples []float64) (mean, spread float64) {
	for _, x := range samples {
		mean += x / float64(len(samples))
	}
	return mean, slices.Max(samples) - slices.Min(samples)
}
func (m Measurement) Complete(n int) bool {
	if !m.OK || m.Exit != 0 || n < 2 || len(m.Samples) != n {
		return false
	}
	mean, spread := summary(m.Samples)
	return !math.IsInf(mean, 0) && !math.IsInf(spread, 0) && mean == m.Mean && spread == m.Spread
}

type Before struct {
	Page, Base string
	Observed   map[string]Measurement
	Questions  []Failure
}

// Comparison keeps the actual outcomes of the mapped tests on the original
// implementation. A failing command by itself might just be an import error.
type Comparison struct {
	Exit     int
	Digest   string
	Outcomes map[string]Outcome
}
type Checks struct {
	Replay    map[string]Comparison `json:",omitempty"`
	Items     map[string]Measurement
	Fails     []Failure
	Exempt    []string
	Cases     map[string]Test
	ForReview []string
}
type Suite struct {
	Page             agreement.Page
	Project          agreement.Project
	Lab              Lab
	Source, Original string
	Before           Before
	Decisions        map[string]string
	Segment          int
	Cases            map[string]string
	Changed          []string
}

const (
	Fix   = "修复"
	Leave = "不管"
)

func excerpt(out string, n int) string {
	s := strings.TrimSpace(strings.ToValidUTF8(out, "�"))
	if len(s) <= n {
		return s
	}
	s = s[len(s)-n:]
	for len(s) > 0 && !utf8.RuneStart(s[0]) {
		s = s[1:]
	}
	return "…" + s
}

func (s Suite) measure(ctx context.Context, tree string, command agreement.Command, prep Prepare) (Measurement, Tests, error) {
	var m Measurement
	count := 1
	if t := command.Metric; t != nil {
		count = t.Samples
	}
	var ts Tests
	for i := 0; i < count; i++ {
		r, err := s.Lab.Run(ctx, tree, command, prep)
		if err != nil {
			return m, nil, err
		}
		m.OK, m.Exit, m.Detail, m.Digest = r.Passed(), r.Exit, excerpt(r.Output, 1200), agreement.Digest(r.Output)
		if r.Grade != nil {
			m.Grade = r.Grade
			for _, id := range r.Missed {
				if !slices.Contains(m.Missed, id) {
					m.Missed = append(m.Missed, id)
				}
			}
		}
		if i == 0 {
			ts = r.Tests
		} else {
			for name, v := range ts {
				if r.Tests[name].Outcome != v.Outcome {
					v.Outcome = Ambiguous
					ts[name] = v
				}
			}
		}
		if !m.OK {
			m.Failures = map[string]string{}
			for name, v := range r.Tests {
				if v.Outcome == Ambiguous {
					m.Failures = nil
					break
				}
				// The output of a failed command may also contain build, import or
				// runner errors. Never waive an unidentified or newly changed failure.
				if v.Outcome == Failed && v.Detail != "" {
					m.Failures[name] = agreement.Digest(v.Detail)
				}
			}
			return m, ts, nil
		}
		if r.Metric != nil {
			m.Samples = append(m.Samples, *r.Metric)
		}
	}
	if len(m.Samples) > 0 {
		m.Mean, m.Spread = summary(m.Samples)
		if !m.Complete(count) {
			return m, ts, errors.New("数值超出范围")
		}
	}
	return m, ts, nil
}

func (s Suite) Baseline(ctx context.Context, base string) (Before, error) {
	b := Before{Page: s.Page.Hash, Base: base, Observed: map[string]Measurement{}}
	if e := s.Page.CheckProject(s.Project); e != nil {
		return b, e
	}
	for _, a := range s.Page.Criteria {
		if a.Kind != agreement.Check || a.Expect == agreement.Absent {
			continue
		}
		cmd, _ := s.Project.Lookup(a.Text)
		m, _, e := s.measure(ctx, s.Original, cmd, nil)
		if e != nil {
			return b, fmt.Errorf("开工前 %s 没验完 %w", a.ID, e)
		}
		if t := cmd.Metric; t != nil && !m.Complete(t.Samples) {
			return b, fmt.Errorf("%s 开工前没有测完 %d 次，无法确定波动", a.ID, t.Samples)
		}
		b.Observed[a.ID] = m
		if (a.Expect == agreement.NowFails) == m.OK {
			note := "开工前已经过了，需要补复现"
			if !m.OK {
				note = fmt.Sprintf("开工前检查未通过，退出码 %d %s", m.Exit, m.Detail)
			}
			b.Questions = append(b.Questions, Failure{a.ID, note})
		}
	}
	return b, nil
}

func (b Before) CanLeave(a agreement.Criterion) bool {
	m, ok := b.Observed[a.ID]
	return ok && a.ID == "A0" && len(a.Requirements) == 0 && a.Expect == agreement.NowPasses && len(m.Failures) > 0 && m.Exit == 1
}

func (b Before) Confirm(p agreement.Page, base string, choices map[string]string) error {
	if b.Page != p.Hash || b.Base != base {
		return errors.New("基线或约定已经变了")
	}
	required := map[string]bool{}
	for _, a := range p.Criteria {
		if a.Kind != agreement.Check || a.Expect == agreement.Absent {
			continue
		}
		m, ok := b.Observed[a.ID]
		if !ok || m.Digest == "" {
			return fmt.Errorf("%s 没有开工前的结果", a.ID)
		}
		if (a.Expect == agreement.NowFails) != m.OK {
			continue
		}
		required[a.ID] = true
		v := choices[a.ID]
		if v != Fix && !(v == Leave && b.CanLeave(a)) {
			return fmt.Errorf("%s 基线和约定不一致，请先处理", a.ID)
		}
	}
	if len(required) != len(choices) {
		return errors.New("带了不属于这次批准的决定")
	}
	return nil
}

func (s Suite) exempt(a agreement.Criterion, m Measurement) bool {
	old := s.Before.Observed[a.ID]
	if s.Decisions[a.ID] != Leave || !s.Before.CanLeave(a) || m.Exit != old.Exit || len(m.Failures) == 0 {
		return false
	}
	for k, h := range m.Failures {
		if old.Failures[k] != h {
			return false
		}
	}
	return m.Digest == old.Digest
}

func testRef(value string) (string, string, error) {
	file, name, _ := strings.Cut(value, "#")
	if !agreement.Local(file) || strings.TrimSpace(name) == "" || strings.TrimSpace(name) != name || strings.ContainsAny(name, "\n\r\x00") {
		return "", "", errors.New("请写成 相对文件名#完整测试名，例如 unittest 的 test_edge (test_api.Cases) ... ok 写作 test_api.py#test_edge，省略括号和类名")
	}
	return file, name, nil
}
func (s Suite) VerifyCase(name string, ts Tests) (Test, error) {
	file, test, e := testRef(name)
	if e != nil {
		return Test{}, e
	}
	if !s.Project.Test(file) {
		return Test{}, fmt.Errorf("%s 没有匹配项目测试目录", file)
	}
	body, e := Read(s.Source, file, OutputLimit)
	if e != nil {
		return Test{}, fmt.Errorf("找不到测试文件 %s", file)
	}
	x := ts[test]
	if x.Outcome != Pass {
		detail := fmt.Sprintf("找不到唯一的通过记录 %s，结果 %q", test, x.Outcome)
		if x.Outcome == "" {
			var hints []string
			for name, t := range ts {
				if t.Outcome != Pass || len(name) > 120 || strings.ContainsAny(name, "\n\r\x00") {
					continue
				}
				first, _, _ := strings.Cut(name, "/")
				if first != "" && strings.Contains(string(body), first) {
					hints = append(hints, name)
				}
			}
			slices.Sort(hints)
			if len(hints) > 0 {
				detail += "。文件中能找到且本次通过的测试名包括 " + fmt.Sprintf("%q", hints[:min(len(hints), 8)]) + "，核对含义后按实际名称填写"
			}
		}
		return Test{}, errors.New(detail)
	}
	if x.File != "" {
		if strings.TrimPrefix(x.File, "./") != file {
			return Test{}, fmt.Errorf("报告里的测试文件和 %s 不一致", file)
		}
	} else {
		first, _, _ := strings.Cut(test, "/")
		if first == "" || !strings.Contains(string(body), first) {
			return Test{}, fmt.Errorf("%s 中找不到 %s", file, first)
		}
	}
	x.File = file
	return x, nil
}

func (s Suite) Check(ctx context.Context) (Checks, error) {
	c := Checks{Items: map[string]Measurement{}, Cases: map[string]Test{}}
	fail := func(id, msg string) { c.Fails = append(c.Fails, Failure{id, msg}) }
	if e := s.Page.CheckProject(s.Project); e != nil {
		return c, e
	}
	var infra []error
	seen := map[string]bool{}
	for _, a := range s.Page.Criteria {
		for _, tc := range a.Cases {
			seen[tc.ID] = true
		}
	}
	for id := range s.Cases {
		if !seen[id] {
			fail("cases", "测试对应表中有约定未列出的情况 "+id)
			break
		}
	}
	for _, a := range s.Page.ForSegment(s.Segment) {
		if a.Kind != agreement.Check {
			continue
		}
		cmd, _ := s.Project.Lookup(a.Text)
		m, ts, e := s.measure(ctx, s.Source, cmd, nil)
		if e != nil {
			infra = append(infra, fmt.Errorf("%s 不能确认检查结果 %w", a.ID, e))
			continue
		}
		c.Items[a.ID] = m
		if !m.OK {
			if s.exempt(a, m) {
				c.Exempt = append(c.Exempt, a.ID)
			} else {
				if s.Before.Observed[a.ID].OK && (m.Exit > 1 || len(ts) == 0) {
					base, _, err := s.measure(ctx, s.Original, cmd, nil)
					if err != nil || !base.OK {
						infra = append(infra, fmt.Errorf("%s 原先通过的基线现在跑不通，请检查环境", a.ID))
						continue
					}
				}
				fail(a.ID, fmt.Sprintf("退出码 %d %s", m.Exit, diagnosis(m, ts)))
			}
		} else if t := cmd.Metric; t != nil && !t.Meets(m.Mean) {
			fail(a.ID, fmt.Sprintf("均值 %g 波动 %g，要求 %s %g", m.Mean, m.Spread, t.Relation, t.Threshold))
		}
		for _, id := range m.Missed {
			fail(a.ID+"#"+id, "红线样例未通过")
		}
		var tests []Test
		for _, tc := range a.Cases {
			value := s.Cases[tc.ID]
			if value == "" {
				fail(tc.ID, ".fw/cases.json 缺少这条测试对应关系")
				continue
			}
			var test Test
			var e error
			if cmd.Metric != nil && cmd.Metric.Suite != "" {
				test, e = mappedSample(value, ts)
			} else {
				test, e = s.VerifyCase(value, ts)
			}
			if e != nil {
				fail(tc.ID, e.Error())
				continue
			}
			c.Cases[tc.ID] = test
			tests = append(tests, test)
		}
		// Run the candidate tests on the original implementation. A failed
		// compilation is not evidence that the proposed test reproduces a bug.
		if m.OK && len(tests) > 0 && (a.Expect == agreement.NowPasses || a.Expect == agreement.NowFails) {
			old, events, err := s.measure(ctx, s.Original, cmd, s.overlay)
			if err != nil {
				infra = append(infra, fmt.Errorf("%s 无法在基线上核验测试 %w", a.ID, err))
				continue
			}
			if c.Replay == nil {
				c.Replay = make(map[string]Comparison)
			}
			comparison := Comparison{Exit: old.Exit, Digest: old.Digest, Outcomes: make(map[string]Outcome)}
			for _, v := range tests {
				if event, ok := events[v.Name]; ok {
					comparison.Outcomes[v.Name] = event.Outcome
				}
			}
			c.Replay[a.ID] = comparison
			if a.Expect == agreement.NowPasses {
				for _, v := range tests {
					if events[v.Name].Outcome != Pass {
						fail(a.ID, "记录原有行为的测试在旧代码上没过 "+v.Name)
						break
					}
				}
			} else {
				caught := slices.ContainsFunc(tests, func(t Test) bool { return events[t.Name].Outcome == Failed })
				switch {
				case old.Exit != 0 && caught:
				case old.OK && slices.ContainsFunc(tests, func(t Test) bool { return events[t.Name].Outcome == Pass }):
					fail(a.ID, "新测试在旧代码上仍然通过，没有复现约定中的差异")
				default:
					c.ForReview = append(c.ForReview, a.ID+" 的测试在基线上没有可定位的失败，核对是否依赖新接口 "+old.Detail)
				}
			}
		}
	}
	sort.Strings(c.Exempt)
	return c, errors.Join(infra...)
}

func (s Suite) overlay(work string) error {
	for _, name := range s.Changed {
		if !s.Project.Test(name) {
			continue
		}
		contents, e := Read(s.Source, name, OutputLimit)
		if os.IsNotExist(e) {
			continue
		} // Never delete baseline tests.
		if e != nil {
			return e
		}
		if e = put(work, name, contents, false); e != nil {
			return e
		}
	}
	return nil
}
func put(work, name string, b []byte, exclusive bool) error {
	if !agreement.Local(name) {
		return fmt.Errorf("不能写 %q", name)
	}
	root, e := os.OpenRoot(work)
	if e != nil {
		return e
	}
	defer root.Close()
	if i := strings.LastIndexByte(name, '/'); i >= 0 {
		// A path inside the copy must not redirect writes to a different
		// in-tree file via a tracked symlink.
		path := ""
		for _, component := range strings.Split(name[:i], "/") {
			path += component
			if st, err := root.Lstat(path); err == nil && !st.IsDir() {
				return fmt.Errorf("路径包含非目录 %q", path)
			} else if err != nil && !os.IsNotExist(err) {
				return err
			}
			path += "/"
		}
		if e = root.MkdirAll(name[:i], 0700); e != nil {
			return e
		}
	}
	if !exclusive {
		if e = root.Remove(name); e != nil && !os.IsNotExist(e) {
			return e
		}
	}
	f, e := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	_, e = f.Write(b)
	return errors.Join(e, f.Close())
}

func fingerprint(v any) string { b, _ := json.Marshal(v); return agreement.Digest(string(b)) }
