package flow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/atlas"
	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/exercise"
	"github.com/ckanner/flywheel/internal/project"
)

// Peer is an immutable integration input. The source is always a registered
// repository. Neither the operator nor map.md supplies a filesystem path.
type Peer struct{ Alias, Root, Target, Tree string }

func (o Order) checkPeers(p agreement.Page) error {
	if len(o.Peers) == 0 {
		return nil
	}
	if o.Part == nil || p.Output != "代码" || !slices.ContainsFunc(p.Criteria, func(c agreement.Criterion) bool { return c.Kind == agreement.Action }) {
		return errors.New("跨仓库的最后一块要写操作验收，在合并前联调")
	}
	for i, v := range o.Peers {
		if !atlas.Alias(v.Alias) || !filepath.IsAbs(v.Root) || filepath.Clean(v.Root) != v.Root || v.Root == "/" || v.Root == o.Root || !evidence.ObjectID(v.Tree) || v.Target == "" || i > 0 && o.Peers[i-1].Alias >= v.Alias {
			return errors.New("联调仓库、版本或目标分支无效")
		}
	}
	return nil
}

// A predecessor may still be awaiting joint approval. Freeze its actual
// candidate, then require the same tree on the target before starting work.
func (b Brief) partners(ctx context.Context, m atlas.Map, v *atlas.Board, x atlas.Block) ([]Peer, error) {
	id, err := m.Integration()
	if err != nil || id == "" || x.ID != id {
		return nil, err
	}
	var out []Peer
	for _, block := range m.Blocks {
		if block.Repo == x.Repo || block.Completion == "design" || slices.ContainsFunc(out, func(p Peer) bool { return p.Alias == block.Repo }) {
			continue
		}
		site, ok := b.Sites[block.Repo]
		if !ok {
			return nil, errors.New("联调仓库未登记")
		}
		repo := project.Git{Dir: site.Root}
		head, e := repo.Resolve(ctx, site.Project.Git.Into)
		if e != nil {
			return nil, e
		}
		var tree string
		for _, prior := range m.Blocks {
			if prior.Repo != block.Repo || prior.Completion == "design" {
				continue
			}
			part := v.Part(prior.ID)
			if part == nil || !evidence.ObjectID(part.Tree) {
				return nil, fmt.Errorf("%s 还没有联调版本", prior.ID)
			}
			switch part.State {
			case "candidate":
				if tree != "" {
					return nil, errors.New("同一仓库还有多份候选，请先逐一合并")
				}
				tree = part.Tree
			case "done":
				if part.End == "" || !repo.Includes(ctx, head, part.End) {
					return nil, fmt.Errorf("%s 的交付已不在目标分支上", prior.ID)
				}
			default:
				return nil, fmt.Errorf("%s 尚未交付或等待确认", prior.ID)
			}
		}
		if tree == "" {
			tree, e = repo.Tree(ctx, head)
			if e != nil {
				return nil, e
			}
		}
		out = append(out, Peer{Alias: block.Repo, Root: site.Root, Target: site.Project.Git.Into, Tree: tree})
	}
	slices.SortFunc(out, func(a, b Peer) int { return strings.Compare(a.Alias, b.Alias) })
	return out, nil
}

// Recheck on authorization, on both sides of the exercise and again at the
// write boundary. A push to a second repository invalidates prior evidence.
func (o Order) CheckPeers(ctx context.Context) error {
	for _, p := range o.Peers {
		g, e := project.Repository(ctx, p.Root)
		if e != nil || g.Dir != p.Root {
			return fmt.Errorf("联调仓库 %s 的位置变化", p.Alias)
		}
		head, e := g.Resolve(ctx, p.Target)
		if e != nil {
			return e
		}
		if tree, e := g.Tree(ctx, head); e != nil || tree != p.Tree {
			return fmt.Errorf("联调仓库 %s 的目标分支已变化，需重新核对后块约定并验收", p.Alias)
		}
	}
	return nil
}

func (o Order) exercisePeers(ctx context.Context, lab *exercise.Lab, root string) error {
	if err := o.CheckPeers(ctx); err != nil {
		return err
	}
	if len(o.Peers) == 0 {
		return nil
	}
	if err := os.Mkdir(root, 0700); err != nil {
		return err
	}
	lab.Peers = map[string]string{}
	for _, p := range o.Peers {
		dst := filepath.Join(root, p.Alias)
		if e := (project.Git{Dir: p.Root}).Export(ctx, p.Tree, dst); e != nil {
			return e
		}
		lab.Peers[p.Alias] = dst
		lab.Hidden = append(lab.Hidden, p.Root)
	}
	return nil
}

// Reviewers need to check the interface that will be exercised, including
// a predecessor that is still awaiting joint approval. Export only readable
// text from the frozen tree. The exercise has a separate execution sandbox.
func (o Order) reviewPeers(ctx context.Context, root string) error {
	if len(o.Peers) == 0 {
		return nil
	}
	dir := filepath.Join(root, ".fw", "peers")
	if e := os.Mkdir(dir, 0700); e != nil {
		return e
	}
	for _, p := range o.Peers {
		g, e := project.Repository(ctx, p.Root)
		if e != nil || g.Dir != p.Root || !atlas.Alias(p.Alias) || !evidence.ObjectID(p.Tree) {
			return errors.New("联调接口的只读副本来源无效")
		}
		m, e := g.Material(ctx, p.Tree, "")
		if e != nil {
			return e
		}
		if e = m.Write(filepath.Join(dir, p.Alias)); e != nil {
			return e
		}
	}
	return nil
}
