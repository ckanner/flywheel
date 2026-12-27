package agreement

import (
	"fmt"
	"slices"
	"strings"
)

// A change describes one OLD numbered item. New items have no source.
// A rename preserves content and links, a rewrite intentionally changes it.
type Change struct {
	From string `json:"from"`
	How  string `json:"how"`
	To   string `json:"to"`
}

const (
	Keep    = "没变"
	Rewrite = "改写"
	Delete  = "删除"
	Rename  = "改号"
)

type element struct {
	kind, text string
	links      []string
}

func (p Page) elements() map[string]element {
	es := make(map[string]element)
	for _, r := range p.Requirements {
		es[r.ID] = element{"R", r.Text, nil}
	}
	for _, item := range p.Exclusions {
		es[item.ID] = element{"N", item.Text, nil}
	}
	for _, a := range p.Criteria {
		es[a.ID] = element{"A", strings.Join([]string{a.Kind, a.Expect, a.Text, fmt.Sprint(a.Compare)}, "\000"), a.Requirements}
		for _, c := range slices.Concat(a.Cases, a.Steps) {
			es[c.ID] = element{"case", c.Text, []string{a.ID}}
		}
	}
	for _, s := range p.Segments {
		es[s.ID] = element{"segment", s.Text, s.Requirements}
	}
	return es
}

// ConfirmChanges checks the claimed mapping against both frozen pages.
// A renamed dependency alone does not rewrite an item's content.
func ConfirmChanges(old, next Page, changes []Change) error {
	before, after := old.elements(), next.elements()
	if len(changes) != len(before) {
		return fmt.Errorf("旧版的每条需求、不做项、验收、子项和分段都要标注一次，应有 %d 条", len(before))
	}
	used, targets := map[string]Change{}, map[string]string{}
	for _, c := range changes {
		o, ok := before[c.From]
		if _, seen := used[c.From]; !ok || seen {
			return fmt.Errorf("未找到或重复标注 %q", c.From)
		}
		used[c.From] = c
		_, remains := after[c.From]
		if c.How == Delete {
			if c.To != "" || remains {
				return fmt.Errorf("%s 标为删除，新版仍在用或指定了新编号", c.From)
			}
			continue
		}
		n, ok := after[c.To]
		if !ok || o.kind != n.kind || targets[c.To] != "" {
			return fmt.Errorf("%s 对应的新条目 %q 不存在、种类不同或重复", c.From, c.To)
		}
		targets[c.To] = c.From
		if c.How != Keep && c.How != Rewrite && c.How != Rename || c.How == Keep && c.To != c.From || c.How == Rename && c.To == c.From {
			return fmt.Errorf("%s 改动标注与编号不符", c.From)
		}
	}
	for _, c := range changes {
		if c.How == Delete {
			continue
		}
		o, n := before[c.From], after[c.To]
		refs := make([]string, len(o.links))
		for i, k := range o.links {
			refs[i] = used[k].To
		}
		links := slices.Clone(n.links)
		slices.Sort(refs)
		slices.Sort(links)
		changed := o.text != n.text || !slices.Equal(refs, links)
		if changed != (c.How == Rewrite) {
			return fmt.Errorf("%s 与 %s 内容变化和标注不符", c.From, c.To)
		}
	}
	return nil
}

func ChangeIndex(changes []Change) map[string]Change {
	m := make(map[string]Change, len(changes))
	for _, c := range changes {
		m[c.From] = c
	}
	return m
}
