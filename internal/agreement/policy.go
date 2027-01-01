package agreement

import (
	"fmt"
	"io/fs"
	"math"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/ckanner/flywheel/internal/pathpattern"
	"github.com/ckanner/flywheel/internal/sandbox"
)

// Project is copied into the approval, never loaded from the working tree.
type Project struct {
	Git   struct{ From, Into string }
	Check map[string]Command
	Paths struct{ Tests, Risky, Protected, Bring []string }
	App   Application
	Facts map[string]string
	Never []string
}
type Command struct {
	Run, Report string
	Timeout     int
	Metric      *Target
}
type Target struct {
	Relation  string
	Threshold float64
	Samples   int
	Suite     string `json:",omitempty"`
}

var SuiteID = regexp.MustCompile(`^[a-f0-9]{64}$`).MatchString

func (m *Target) Meets(v float64) bool {
	if m == nil {
		return false
	}
	return m.Relation == "<=" && v <= m.Threshold || m.Relation == ">=" && v >= m.Threshold
}
func Local(s string) bool {
	return fs.ValidPath(s) && s != "." && !strings.ContainsAny(s, "\\\x00\r\n") && !strings.HasPrefix(s, "/") && !Reserved(s)
}
func Reserved(s string) bool {
	first, _, _ := strings.Cut(s, "/")
	if strings.EqualFold(first, ".fw") {
		return true
	}
	for _, name := range strings.Split(s, "/") {
		if sandbox.Protected(name) {
			return true
		}
	}
	return false
}
func Matches(patterns []string, path string) bool {
	return slices.ContainsFunc(patterns, func(s string) bool {
		re, err := pathpattern.Glob(s)
		return err == nil && re.MatchString(path)
	})
}
func (p Project) Test(path string) bool {
	return Local(path) && (Matches(p.Paths.Tests, path) || Matches(p.Paths.Protected, path))
}
func (p Project) Lookup(run string) (Command, bool) {
	for _, c := range p.Check {
		if run == c.Run {
			return c, true
		}
	}
	return Command{}, false
}
func (p Project) Validate() error {
	used := map[string]bool{}
	for key, c := range p.Check {
		if key == "" || strings.TrimSpace(c.Run) == "" || strings.ContainsAny(c.Run, "\x00\r\n") || used[c.Run] || c.Timeout < 0 || c.Timeout > 86400 {
			return fmt.Errorf("项目检查 %q 缺少唯一命令或超时无效", key)
		}
		used[c.Run] = true
		if t := c.Metric; t != nil && t.Suite != "" && (!SuiteID(t.Suite) || c.Report != "" || t.Relation != ">=" || t.Threshold <= 0) {
			return fmt.Errorf("%s 样例评分需要有效题集、正的最低分，不能另配报告", key)
		}
		if c.Report != "" && !Local(c.Report) {
			return fmt.Errorf("%s 的测试报告路径无效", key)
		}
		if t := c.Metric; t != nil && (t.Samples < 2 || t.Samples > 100 || !slices.Contains([]string{"<=", ">="}, t.Relation) || math.IsInf(t.Threshold, 0) || math.IsNaN(t.Threshold)) {
			return fmt.Errorf("%s 缺少量化条件或重复次数", key)
		}
	}
	for _, pat := range slices.Concat(p.Paths.Tests, p.Paths.Protected, p.Paths.Risky) {
		if _, e := pathpattern.Glob(pat); e != nil {
			return fmt.Errorf("路径 %s 无效 %w", pat, e)
		}
	}
	for _, path := range p.Paths.Bring {
		if !Local(path) {
			return fmt.Errorf("带入路径不安全 %q", path)
		}
	}
	return nil
}

// A literal file can be tested exactly. For two unspecialized globs, only
// grant unattended work if disjoint literal prefixes prove them disjoint.
func overlaps(a, b string) bool {
	const wild = "*?["
	a, b = strings.ToLower(a), strings.ToLower(b)
	if !strings.ContainsAny(a, wild) && !strings.HasSuffix(a, "/") {
		return Matches([]string{b}, a)
	}
	if !strings.ContainsAny(b, wild) && !strings.HasSuffix(b, "/") {
		return Matches([]string{a}, b)
	}
	if n := strings.IndexAny(a, wild); n >= 0 {
		a = a[:n]
	}
	if n := strings.IndexAny(b, wild); n >= 0 {
		b = b[:n]
	}
	return strings.HasPrefix(a, b) || strings.HasPrefix(b, a)
}
func (p Page) Risk(project Project) bool {
	for _, a := range p.Scope {
		for _, b := range project.Paths.Risky {
			if overlaps(a, b) {
				return true
			}
		}
	}
	return false
}
func (p Page) CheckProject(project Project) error {
	if err := project.Validate(); err != nil {
		return err
	}
	if p.Size == "小" && p.Risk(project) {
		return fmt.Errorf("可能碰到高风险路径，请改成中或缩小范围")
	}
	for _, path := range p.Protected {
		if !Local(path) || !Matches(project.Paths.Protected, path) || !Matches(p.Scope, path) {
			return fmt.Errorf("受保护的测试 %s 需要在范围内逐一列出", path)
		}
	}
	for _, a := range p.Criteria {
		if a.Kind == Action && p.Output == "代码" {
			if err := project.App.Validate(a.Compare); err != nil {
				return fmt.Errorf("%s %w", a.ID, err)
			}
		}
		if a.Kind != Check {
			continue
		}
		c, ok := project.Lookup(a.Text)
		if !ok {
			return fmt.Errorf("%s 不是已确认的项目检查 %q", a.ID, a.Text)
		}
		if (a.Expect == Metric) != (c.Metric != nil) {
			return fmt.Errorf("%s 量化检查和目标不匹配", a.ID)
		}
	}
	return nil
}

type Bounds struct {
	Return, Approve []string
	HighEffort      bool
}

func (p Page) Bounds(project Project, paths []string, automatic bool) Bounds {
	var b Bounds
	for _, name := range paths {
		protected := Matches(project.Paths.Protected, name)
		switch {
		case !Local(name) || protected && !slices.Contains(p.Protected, name):
			b.Return = append(b.Return, name)
		case !Matches(p.Scope, name) || automatic && Matches(project.Paths.Risky, name):
			b.Approve = append(b.Approve, name)
		case protected:
			b.HighEffort = true
		}
	}
	sort.Strings(b.Return)
	sort.Strings(b.Approve)
	return b
}

type Permission struct{ ExplicitUnattended, First, BaselineClear bool }

func (p Page) CanStart(project Project, req Permission) bool {
	return req.ExplicitUnattended && req.First && req.BaselineClear && p.Output == "代码" && (p.Size == "小" || p.Size == "中") && p.Design == "不用" && !p.Risk(project) && len(p.Questions) == 0 && p.Validate() == nil && p.CheckProject(project) == nil
}
