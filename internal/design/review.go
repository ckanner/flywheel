package design

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/exercise"
	"github.com/ckanner/flywheel/internal/task"
)

// Choice is the only part a planner writes. References are resolved solely
// through the bundle that the user attached to this task.
type Choice struct {
	ID        string     `json:"id"`
	Compare   []Pair     `json:"compare"`
	Responses []Response `json:"responses"`
}
type Pair struct {
	Step  string `json:"step"`
	Page  string `json:"page"`
	State string `json:"state"`
}
type Response struct {
	Issue    string `json:"issue"`
	Decision string `json:"decision"`
	Reason   string `json:"reason"`
}
type Critique struct {
	Pages []Note `json:"pages"`
}
type Note struct {
	ID          string   `json:"id"`
	Interaction string   `json:"interaction"`
	Copy        string   `json:"copy"`
	API         string   `json:"api"`
	Suggestions []string `json:"suggestions"`
}

type Sheet struct {
	ID, Reviewer string
	Critique     Critique
}
type Signed struct {
	Bundle Bundle
	Choice Choice
	Sheet  Sheet
}

var states = []string{"empty", "working", "error", "done"}

func (b Bundle) Check(c Choice, p agreement.Page) error {
	if c.ID != b.ID() || p.Design == "不用" || p.Design == "要出稿" && b.Manifest.Source == "existing" {
		return errors.New("稿号或来源与本次约定不符")
	}
	if _, err := b.list(); err != nil {
		return err
	}
	if p.Output == "设计稿" {
		if len(c.Compare) != 0 {
			return errors.New("只交设计稿，不能交付操作对照")
		}
		for _, a := range p.Criteria {
			if a.Kind == agreement.Check {
				return errors.New("只交稿时直接在稿上验，不执行代码检查")
			}
		}
		return nil
	}
	needed := map[string]bool{}
	for _, page := range b.Manifest.Pages {
		for i, v := range page.states() {
			if v != "" {
				needed[page.ID+"."+states[i]] = true
			}
		}
	}
	steps := map[string]bool{}
	for _, a := range exercise.Steps(p.Criteria) {
		if a.Compare {
			steps[a.ID] = true
		}
	}
	for _, pair := range c.Compare {
		k := pair.Page + "." + pair.State
		if !steps[pair.Step] || !needed[k] {
			return fmt.Errorf("%s 与 %s 的对照重复或不在清单里", pair.Step, k)
		}
		delete(steps, pair.Step)
		delete(needed, k)
	}
	if len(steps) != 0 || len(needed) != 0 {
		return fmt.Errorf("逐个状态和操作一一对照，还缺 %d 个状态、%d 个操作", len(needed), len(steps))
	}
	return nil
}
func (b Bundle) Notes(v Critique) error {
	if len(v.Pages) != len(b.Manifest.Pages) || len(task.JSON(v)) > 128<<10 {
		return errors.New("请按清单逐页审稿，意见限 128 KiB")
	}
	for i, n := range v.Pages {
		if n.ID != b.Manifest.Pages[i].ID || !text(n.Interaction) || !text(n.Copy) || !text(n.API) || len(n.Suggestions) > 30 {
			return fmt.Errorf("请查明 %s 的交互、文案和接口支持情况", b.Manifest.Pages[i].ID)
		}
		for _, s := range n.Suggestions {
			if !text(s) {
				return errors.New("请写具体建议")
			}
		}
	}
	return nil
}
func (s Sheet) Issues() map[string]string {
	m := map[string]string{}
	for _, n := range s.Critique.Pages {
		for i, x := range n.Suggestions {
			m[fmt.Sprintf("%s.%d", n.ID, i+1)] = x
		}
	}
	return m
}
func (s Sheet) Responses(c Choice) error {
	need := s.Issues()
	for _, r := range c.Responses {
		if need[r.Issue] == "" || !slices.Contains([]string{"采纳", "不采纳"}, r.Decision) || !text(r.Reason) {
			return errors.New("每条意见都要注明编号、采纳或不采纳、具体理由")
		}
		delete(need, r.Issue)
	}
	if len(need) > 0 {
		return errors.New("请在 design.json 逐条写明采纳或不采纳和理由")
	}
	return nil
}
func (s *Signed) Validate(p agreement.Page) error {
	if s == nil {
		if p.Design != "不用" || p.Output == "设计稿" {
			return errors.New("需要先在规划会话中导入、评审并确认稿件")
		}
		return nil
	}
	if s.Sheet.ID != s.Bundle.ID() || s.Bundle.Reviewer() != s.Sheet.Reviewer {
		return errors.New("稿件和审稿记录不匹配")
	}
	if err := s.Bundle.Check(s.Choice, p); err != nil {
		return err
	}
	if err := s.Bundle.Notes(s.Sheet.Critique); err != nil {
		return err
	}
	return s.Sheet.Responses(s.Choice)
}

// Reference is a stable receipt label, not a path taken from the model.
func (s *Signed) Reference(step string) string {
	if s == nil {
		return ""
	}
	for _, pair := range s.Choice.Compare {
		if pair.Step != step {
			continue
		}
		for _, p := range s.Bundle.Manifest.Pages {
			if i := slices.Index(states, pair.State); p.ID == pair.Page && i >= 0 {
				out := "design-" + p.states()[i]
				if p.Before != "" {
					out += " / design-" + p.Before
				}
				return out
			}
		}
	}
	return ""
}
func (s *Signed) ReferenceNames(steps []exercise.Step) map[string]string {
	m := map[string]string{}
	for _, step := range steps {
		if name := s.Reference(step.ID); name != "" {
			m[step.ID] = name
		}
	}
	return m
}
func (s *Signed) Captions() []string {
	var out []string
	for _, p := range s.Bundle.Manifest.Pages {
		out = append(out, p.ID+" "+p.Title+" · "+strings.Join(p.states(), "　"))
	}
	return out
}
