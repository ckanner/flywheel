// Package atlas validates the frozen project map. A block contains a repo
// alias only. The caller supplies the trusted set of local repositories.
package atlas

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/ckanner/flywheel/internal/agreement"
)

type Map struct {
	Goal       string   `json:"goal"`
	Why        string   `json:"why"`
	Interfaces []string `json:"interfaces"`
	Blocks     []Block  `json:"blocks"`
	Excluded   []string `json:"excluded"`
}
type Block struct {
	ID           string   `json:"id"`
	Title        string   `json:"title"`
	Repo         string   `json:"repo"`
	After        []string `json:"after"`
	Requirements []string `json:"requirements"`
	Completion   string   `json:"completion"`
	What         string   `json:"what"`
	Days         int      `json:"days"`
}
type Link struct {
	Parent, Instance, Revision, Block string
}

func (b Block) Belongs(parent string) string {
	return parent + " 第 " + strings.TrimPrefix(b.ID, "B") + " 块"
}
func (b Block) Check(parent string, p agreement.Page) error {
	if p.Belongs != b.Belongs(parent) || p.Output == "总图" || (p.Output == "设计稿") != (b.Completion == "design") || len(p.Questions) != 0 {
		return fmt.Errorf("%s 请核对所属任务、交付方式和待选项", b.ID)
	}
	want := slices.Clone(b.Requirements)
	var got []string
	for _, r := range p.Requirements {
		got = append(got, r.ID)
	}
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(want, got) {
		return fmt.Errorf("%s 应完整保留总图的编号 %v", b.ID, want)
	}
	return nil
}

var Alias = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`).MatchString
var validID = regexp.MustCompile(`^B[1-9][0-9]{0,4}$`).MatchString

func clean(t string) bool {
	return strings.TrimSpace(t) != "" && len(t) <= 4096 && strings.IndexFunc(t, unicode.IsControl) < 0
}
func (m Map) Find(id string) (Block, bool) {
	for _, v := range m.Blocks {
		if v.ID == id {
			return v, true
		}
	}
	return Block{}, false
}
func (m Map) Validate(p agreement.Page, known func(string) bool) error {
	if p.Output != "总图" || p.Belongs != "" || p.Design != "不用" || len(p.Questions) != 0 || !clean(m.Goal) || !clean(m.Why) || len(m.Interfaces) == 0 || len(m.Blocks) < 2 || len(m.Blocks) > 64 || len(m.Blocks[0].After) > 0 {
		return errors.New("总图须写明目标、拆分理由、接口和 2 至 64 块，第一块可独立开工")
	}
	for _, v := range m.Interfaces {
		if !clean(v) {
			return errors.New("接口不完整")
		}
	}
	required := map[string]bool{}
	for _, r := range p.Requirements {
		required[r.ID] = true
	}
	for _, id := range m.Excluded {
		if !required[id] {
			return fmt.Errorf("不做的需求重复或不存在 %s", id)
		}
		delete(required, id)
	}
	deps := map[string][]string{}
	for _, b := range m.Blocks {
		_, dup := deps[b.ID]
		if !validID(b.ID) || dup || !clean(b.Title) || len(b.Requirements) == 0 || !Alias(b.Repo) || known != nil && !known(b.Repo) {
			return fmt.Errorf("块号、标题、仓库或需求无效 %s", b.ID)
		}
		if b.Completion == "observe" {
			if b.Days < 1 || b.Days > 3650 || !clean(b.What) {
				return fmt.Errorf("%s 要写清观察项目和天数", b.ID)
			}
		} else if b.Completion != "merge" && b.Completion != "design" || b.What != "" || b.Days != 0 {
			return fmt.Errorf("%s 交付方式无效", b.ID)
		}
		for _, id := range b.Requirements {
			if !required[id] {
				return fmt.Errorf("%s 重复分配或未列入需求", id)
			}
			delete(required, id)
		}
		deps[b.ID] = b.After
	}
	if len(required) > 0 {
		return errors.New("总图还有未安排的需求")
	}
	seen := map[string]int{}
	var visit func(string) bool
	visit = func(id string) bool {
		if seen[id] != 0 {
			return seen[id] == 2
		}
		d, ok := deps[id]
		if !ok {
			return false
		}
		seen[id] = 1
		for i, v := range d {
			if slices.Contains(d[:i], v) || !visit(v) {
				return false
			}
		}
		seen[id] = 2
		return true
	}
	for _, b := range m.Blocks {
		if !visit(b.ID) {
			return fmt.Errorf("%s 的依赖重复、缺失或成环", b.ID)
		}
	}
	_, err := m.Integration()
	return err
}
func fingerprint(x any) string {
	data, e := json.Marshal(x)
	if e != nil {
		panic(e)
	}
	return agreement.Digest(string(data))
}

// Bind all promises that affect this block. A rewrite of the interfaces
// requires a new check even if the block titles happen to be unchanged.
func (m Map) Stamp(b Block, p agreement.Page) string {
	var req []agreement.Item
	var checks []agreement.Criterion
	for _, r := range p.Requirements {
		if slices.Contains(b.Requirements, r.ID) {
			req = append(req, r)
		}
	}
	for _, a := range p.Criteria {
		if slices.ContainsFunc(a.Requirements, func(id string) bool { return slices.Contains(b.Requirements, id) }) {
			checks = append(checks, a)
		}
	}
	return fingerprint([]any{b, m.Goal, m.Interfaces, req, checks, p.Exclusions})
}
func (m Map) Confirm(choices map[string]string) error {
	if len(choices) != len(m.Excluded) {
		return errors.New("请逐一确认不做的需求")
	}
	for _, id := range m.Excluded {
		if choices[id] != "不做" {
			return fmt.Errorf("尚未确认不做 %s", id)
		}
	}
	return nil
}
