package atlas

import "errors"

// Integration returns the final code block shared by every code path.
// Design-only handoffs have no executable tree. A one-repository map may
// retain independent endings, with its aggregate reviewed after delivery.
func (m Map) Integration() (string, error) {
	repos := map[string]bool{}
	code := map[string]bool{}
	for _, b := range m.Blocks {
		if b.Completion != "design" {
			repos[b.Repo] = true
			code[b.ID] = true
		}
	}
	if len(repos) < 2 {
		return "", nil
	}
	for _, b := range m.Blocks {
		if !code[b.ID] {
			continue
		}
		reached := map[string]bool{}
		var visit func(string)
		visit = func(id string) {
			if reached[id] {
				return
			}
			reached[id] = true
			x, _ := m.Find(id)
			for _, v := range x.After {
				visit(v)
			}
		}
		visit(b.ID)
		all := true
		for id := range code {
			all = all && reached[id]
		}
		if all {
			return b.ID, nil
		}
	}
	return "", errors.New("多个仓库的代码须在最后一块汇合，合并前一起验收")
}
