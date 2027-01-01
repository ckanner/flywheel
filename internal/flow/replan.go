package flow

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/ckanner/flywheel/internal/atlas"
	"github.com/ckanner/flywheel/internal/project"
)

// Keep the original intake pinned. The starting branch and the current
// delivery branch can diverge, especially after the first part has landed.
type mapSource struct {
	StartCommit, StartTree, TargetCommit, TargetTree string
}

func (b Brief) mapSources(ctx context.Context, m *ProjectMap, dir string) (map[string]mapSource, error) {
	out := map[string]mapSource{}
	for _, block := range m.Blocks {
		name := block.Repo
		if _, ok := out[name]; ok {
			continue
		}
		site, ok := b.Sites[name]
		if !ok || !atlas.Alias(name) {
			return nil, errors.New("总图仓库未登记")
		}
		g, err := project.Repository(ctx, site.Root)
		if err != nil || g.Dir != site.Root {
			return nil, fmt.Errorf("总图仓库 %s 的位置已变更", name)
		}
		resolve := func(branch string) (string, string, error) {
			head, e := g.Resolve(ctx, branch)
			if e != nil {
				return "", "", e
			}
			tree, e := g.Tree(ctx, head)
			return head, tree, e
		}
		head, tree, err := resolve(site.Project.Git.From)
		if err != nil {
			return nil, err
		}
		end, tip := head, tree
		if site.Project.Git.Into != site.Project.Git.From {
			end, tip, err = resolve(site.Project.Git.Into)
			if err != nil {
				return nil, err
			}
		}
		out[name] = mapSource{head, tree, end, tip}
		if dir == "" {
			continue
		}
		copyFiles := func(folder, tree string) error {
			c, err := g.Material(ctx, tree, "")
			if err != nil {
				return err
			}
			return c.Write(filepath.Join(dir, folder, name))
		}
		if err = copyFiles("start", tree); err != nil {
			return nil, err
		}
		if tree != tip {
			if err = copyFiles("delivered", tip); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

func (b Brief) checkMapSources(ctx context.Context, m *ProjectMap, expected map[string]mapSource) error {
	got, e := b.mapSources(ctx, m, "")
	if e != nil {
		return e
	}
	if len(expected) == 0 || digest(expected) != digest(got) {
		return errors.New("总图修订所依据的分支已变化，请重新送审")
	}
	return nil
}

const updatedProjects = "本次修订以当前提交为准。start/仓库别名/ 是各仓库现在的开工分支。交付分支的树不同才另放在 delivered/仓库别名/。mapSources 列出两份版本。核对已经交付的功能、保留的测试、仍须完成的要求，前轮引用的代码有可能已经过时。"
