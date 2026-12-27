// Package agreement parses the single page shared by the user and the judge.
package agreement

import (
	"crypto/sha256"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ckanner/flywheel/internal/pathpattern"
)

type Page struct {
	Belongs                                                                           string `json:",omitempty"`
	Raw, Hash, Title, Original, Output, Size, Design, DesignWhy, Difficulty, NoSecond string
	Scope, Protected, Questions, NonGoals                                             []string
	Requirements, Exclusions                                                          []Item
	Criteria                                                                          []Criterion
	Segments                                                                          []Segment
}
type Item struct{ ID, Text string }
type Segment struct {
	ID, Text     string
	Requirements []string
}
type Criterion struct {
	ID, Kind, Expect, Text string
	Requirements           []string
	Cases                  []Item
	Steps                  []Item `json:",omitempty"`
	Compare                bool
}

const (
	Check     = "检查"
	Review    = "评审"
	Action    = "操作"
	Human     = "你看"
	NowFails  = "现在不过"
	NowPasses = "现在就过"
	Absent    = "还没有"
	Metric    = "量数值"
)

var (
	point      = regexp.MustCompile(`^- ([RNDMS][1-9][0-9]*)\s+(.+)$`)
	criterion  = regexp.MustCompile(`^- (A(?:0|[1-9][0-9]*))\s+\[([^\]]+)\]\s+(.+)$`)
	example    = regexp.MustCompile(`^- (A[0-9]+\.[1-9][0-9]*)\s+(.+)$`)
	references = regexp.MustCompile(`^(.*?)[（(]\s*(R[1-9][0-9]*(?:[\s、,，]+R[1-9][0-9]*)*)\s*[）)]$`)
)

func fields(v string) []string {
	return strings.FieldsFunc(v, func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune("，、,", r) })
}
func splitRefs(s string) (string, []string) {
	if m := references.FindStringSubmatch(s); m != nil {
		return strings.TrimSpace(m[1]), fields(m[2])
	}
	return s, nil
}
func splitValue(s string) (string, string) {
	if i := strings.IndexFunc(s, unicode.IsSpace); i >= 0 {
		return s[:i], strings.TrimSpace(s[i:])
	}
	return s, ""
}
func Digest(raw string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(raw))) }

func Parse(raw string) (Page, error) {
	var p Page
	if !utf8.ValidString(raw) || strings.ContainsRune(raw, 0) || len(raw) > 1<<20 {
		return p, fmt.Errorf("约定需要 1 MiB 内的 UTF-8 文本")
	}
	p.Raw, p.Hash, p.Difficulty = raw, Digest(raw), "默认"
	keys := map[string]bool{}
	section, last := "", ""
	for i, ln := range strings.Split(raw, "\n") {
		line := strings.TrimSpace(ln)
		fail := func(text string) (Page, error) { return Page{}, fmt.Errorf("task.md 第 %d 行 %s", i+1, text) }
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "## ") {
			section = strings.TrimSpace(line[3:])
			if section == "" || keys["## "+section] {
				return fail("重复或空的分节")
			}
			keys["## "+section] = true
			last = ""
			continue
		}
		if section == "" {
			if strings.HasPrefix(line, "# ") {
				if p.Title != "" {
					return fail("重复的标题")
				}
				p.Title = strings.TrimSpace(line[2:])
				continue
			}
			key, v, ok := strings.Cut(strings.TrimPrefix(line, "> "), "：")
			if !ok {
				key, v, ok = strings.Cut(strings.TrimPrefix(line, "> "), ":")
			}
			key, v = strings.TrimSpace(key), strings.TrimSpace(v)
			if !ok || v == "" || keys[key] {
				return fail("缺字段或字段重复 " + key)
			}
			keys[key] = true
			val, why := splitValue(v)
			switch key {
			case "属于":
				p.Belongs = v
			case "原话":
				p.Original = v
			case "交":
				p.Output = val
			case "大小":
				p.Size = val
			case "样子":
				p.Design, p.DesignWhy = val, why
			case "开发":
				p.Difficulty = val
			case "碰到":
				p.Scope = fields(v)
			case "允许改的测试":
				p.Protected = fields(v)
			case "不出另一稿":
				p.NoSecond = v
			default:
				return fail("不认识的字段 " + key)
			}
			continue
		}
		if section == "待选" || section == "要你选" {
			if line != "无" && line != "- 无" {
				p.Questions = append(p.Questions, strings.TrimPrefix(line, "- "))
			}
			continue
		}
		if section == "验收" {
			if m := example.FindStringSubmatch(line); m != nil {
				if last == "" || !strings.HasPrefix(m[1], last+".") || len(ln) == len(strings.TrimLeft(ln, " \t")) {
					return fail("子项要缩进并紧跟对应的检查或操作")
				}
				a := &p.Criteria[len(p.Criteria)-1]
				switch a.Kind {
				case Check:
					a.Cases = append(a.Cases, Item{m[1], m[2]})
				case Action:
					a.Steps = append(a.Steps, Item{m[1], m[2]})
				default:
					return fail("子项只属于检查或操作")
				}
				continue
			}
			m := criterion.FindStringSubmatch(line)
			if m == nil {
				return fail("需要 A 编号、判定方式和预期结果")
			}
			label := strings.Split(strings.ReplaceAll(m[2], ",", "，"), "，")
			a := Criterion{ID: m[1], Kind: strings.TrimSpace(label[0])}
			a.Text, a.Requirements = splitRefs(m[3])
			if len(label) == 2 && a.Kind == Check {
				a.Expect = strings.TrimSpace(label[1])
			} else if len(label) == 2 && a.Kind == Action && label[1] == "和稿并排比" {
				a.Compare = true
			} else if len(label) != 1 {
				return fail("判定方式无效")
			}
			if a.ID == "A0" {
				a.Text = strings.TrimSpace(strings.TrimSuffix(a.Text, "（别弄坏原来的）"))
			}
			p.Criteria = append(p.Criteria, a)
			last = a.ID
			continue
		}
		if section != "要做" && section != "不做" && section != "分段" {
			if criterion.MatchString(line) || example.MatchString(line) || strings.HasPrefix(line, "- R") {
				return fail("请把需求和验收放在各自的分节")
			}
			continue
		}
		m := point.FindStringSubmatch(line)
		if m == nil {
			return fail("需要编号和内容")
		}
		switch {
		case section == "要做" && m[1][0] == 'R':
			p.Requirements = append(p.Requirements, Item{m[1], m[2]})
		case section == "不做" && m[1][0] == 'N':
			p.NonGoals = append(p.NonGoals, m[1])
			p.Exclusions = append(p.Exclusions, Item{m[1], m[2]})
		case section == "分段" && strings.ContainsRune("MS", rune(m[1][0])):
			text, ids := splitRefs(m[2])
			p.Segments = append(p.Segments, Segment{m[1], text, ids})
		default:
			return fail("编号不属于" + section)
		}
	}
	return p, p.Validate()
}

func (p Page) Validate() error {
	if p.Title == "" || p.Original == "" || len(p.Requirements) == 0 || len(p.Criteria) == 0 {
		return fmt.Errorf("缺少标题、原话、需求或验收")
	}
	if !slices.Contains([]string{"小", "中", "大", "超大"}, p.Size) || !slices.Contains([]string{"日常", "默认", "难"}, p.Difficulty) {
		return fmt.Errorf("大小或开发难度无效")
	}
	if !slices.Contains([]string{"代码", "设计稿", "总图"}, p.Output) || !slices.Contains([]string{"不用", "要出稿", "用现成的"}, p.Design) {
		return fmt.Errorf("交付物或样子无效")
	}
	if p.Design == "不用" && p.DesignWhy == "" || p.Output == "设计稿" && p.Design != "要出稿" {
		return fmt.Errorf("请说明不用设计稿的原因，单独交稿要选要出稿")
	}
	if (p.Size == "超大") != (p.Output == "总图") || p.Output == "总图" && len(p.Scope) != 0 {
		return fmt.Errorf("超大任务先交总图，不改代码")
	}
	if p.Output == "代码" && len(p.Scope) == 0 {
		return fmt.Errorf("缺少碰到的路径")
	}
	for _, name := range p.Scope {
		if _, err := pathpattern.Glob(name); err != nil {
			return fmt.Errorf("路径 %s 无效 %w", name, err)
		}
	}
	for _, name := range p.Protected {
		if _, e := pathpattern.Glob(name); e != nil || strings.ContainsAny(name, "*?[]") || strings.HasSuffix(name, "/") {
			return fmt.Errorf("允许改的测试要列出完整路径 %s", name)
		}
	}
	seen := map[string]bool{}
	covered, existing := map[string]bool{}, map[string]bool{}
	for _, i := range p.Requirements {
		if seen[i.ID] {
			return fmt.Errorf("编号重复 %s", i.ID)
		}
		seen[i.ID] = true
		covered[i.ID] = false
	}
	for _, id := range p.NonGoals {
		if seen[id] {
			return fmt.Errorf("编号重复 %s", id)
		}
		seen[id] = true
	}
	actions, compare := false, false
	for _, a := range p.Criteria {
		if seen[a.ID] || a.Text == "" {
			return fmt.Errorf("%s 重复或没有验收内容", a.ID)
		}
		seen[a.ID] = true
		switch a.Kind {
		case Check:
			if !slices.Contains([]string{NowPasses, NowFails, Absent, Metric}, a.Expect) {
				return fmt.Errorf("%s 要写明现在该不该过", a.ID)
			}
			if a.ID != "A0" && len(a.Cases) == 0 {
				return fmt.Errorf("%s 缺少要测的情况", a.ID)
			}
			for _, c := range a.Cases {
				if seen[c.ID] {
					return fmt.Errorf("编号重复 %s", c.ID)
				}
				seen[c.ID] = true
			}
		case Action:
			for _, step := range a.Steps {
				if seen[step.ID] || strings.TrimSpace(step.Text) == "" {
					return fmt.Errorf("%s 重复或缺少操作", step.ID)
				}
				seen[step.ID] = true
			}
			actions = true
			compare = compare || a.Compare
		case Human, Review:
		default:
			return fmt.Errorf("%s 不能由 %s 判", a.ID, a.Kind)
		}
		refs := map[string]bool{}
		for _, id := range a.Requirements {
			if refs[id] {
				return fmt.Errorf("%s 重复引用了 %s", a.ID, id)
			}
			refs[id] = true
			if _, ok := covered[id]; !ok {
				return fmt.Errorf("%s 引用了不存在的需求 %s", a.ID, id)
			}
			covered[id] = true
			if a.Kind == Check && a.Expect != Absent {
				existing[id] = true
			}
		}
	}
	for _, r := range p.Requirements {
		if !covered[r.ID] {
			return fmt.Errorf("%s 没有验收", r.ID)
		}
	}
	if p.Output == "代码" && p.Design != "不用" && (!actions || !compare) {
		return fmt.Errorf("有界面的代码要写明操作、截图和对照的稿件")
	}
	if p.Size == "小" && (len(p.Requirements) != 1 || len(p.Questions) > 0 || len(existing) == 0) {
		return fmt.Errorf("小任务只能有一条需求、现成检查且没有待选项")
	}
	if len(p.Segments) > 1 && p.Size != "大" || p.Size == "大" && len(p.Segments) < 2 {
		return fmt.Errorf("多段任务需要选大并逐段列出需求")
	}
	if len(p.Segments) > 0 {
		assigned := map[string]bool{}
		for _, s := range p.Segments {
			if seen[s.ID] || len(s.Requirements) == 0 {
				return fmt.Errorf("%s 重复或没有需求", s.ID)
			}
			seen[s.ID] = true
			if s.Text == "" || !slices.ContainsFunc(p.Criteria, func(a Criterion) bool {
				return len(a.Requirements) > 0 && !slices.ContainsFunc(a.Requirements, func(r string) bool { return !slices.Contains(s.Requirements, r) })
			}) {
				return fmt.Errorf("%s 缺少段名或本段自己的验收", s.ID)
			}
			for _, id := range s.Requirements {
				if assigned[id] || !covered[id] {
					return fmt.Errorf("%s 重复分配或不存在", id)
				}
				assigned[id] = true
			}
		}
		if len(assigned) != len(covered) {
			return fmt.Errorf("有需求还没有归段")
		}
	}
	return nil
}

// ForSegment includes checks on earlier segments. Cross-segment criteria
// become due on the last segment they refer to. Segment 0 is the whole run.
func (p Page) ForSegment(n int) []Criterion {
	if n <= 0 || n > len(p.Segments) {
		return p.Criteria
	}
	due := map[string]int{}
	for i, s := range p.Segments {
		for _, id := range s.Requirements {
			due[id] = i + 1
		}
	}
	var out []Criterion
	for _, a := range p.Criteria {
		at := 0
		for _, id := range a.Requirements {
			at = max(at, due[id])
		}
		if at == n || a.Kind == Check && at < n {
			out = append(out, a)
		}
	}
	return out
}
