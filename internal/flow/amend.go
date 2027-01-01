package flow

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/project"
	"github.com/ckanner/flywheel/internal/seat"
	"github.com/ckanner/flywheel/internal/task"
)

const revisionPrompt = `这是中途改约定，先读 .fw/feedback.json 和其中的旧版。和用户商量，延续旧版原话，按新要求修订 .fw/draft/task.md。再写 .fw/draft/changes.json，内容是 JSON 数组。旧版每一个 R、N、A、A 的子项、分段各有一项，例如 [{"from":"R1","how":"没变","to":"R1"},{"from":"A2","how":"改写","to":"A2"},{"from":"A3","how":"删除","to":""},{"from":"A4","how":"改号","to":"A5"}]。新增条目用新编号。不要删除仍然需要的功能和测试。等人工送审和批准。`

// Amend preserves the original base and developer checkout. A handwritten
// contract gets a separate planning checkout on the first amendment.
func Amend(ctx context.Context, home, id string, spec task.Spec, request string) (Brief, error) {
	if strings.TrimSpace(request) == "" || len(request) > 16<<10 || !utf8.ValidString(request) || strings.IndexByte(request, 0) >= 0 {
		return Brief{}, errors.New("改动说明无效")
	}
	old, e := Load(home, id, spec)
	if e != nil {
		return Brief{}, e
	}
	var b Brief
	if spec.Brief != "" {
		b, e = LoadBrief(home, id, spec)
		if e != nil {
			return b, e
		}
	} else {
		cfg, e := seat.LoadConfig(home)
		if e != nil {
			return b, e
		}
		p, e := old.Page()
		if e != nil {
			return b, e
		}
		b = Brief{Base: old, Request: p.Original, Planner: cfg.Select("claude", "claude-opus-5-5", "high")}
		repo := project.Git{Dir: old.Root}
		if _, e = os.Lstat(b.PlanTree()); os.IsNotExist(e) {
			e = repo.Checkout(ctx, old.Commit, b.PlanTree())
		} else {
			e = repo.Verify(ctx, old.Commit, b.PlanTree())
		}
		if e != nil {
			return b, e
		}
		if e = clean(ctx, b.PlanTree()); e != nil {
			return b, e
		}
		if _, e = os.Lstat(b.PlanTree() + "/.fw"); e == nil {
			marker, err := evidence.Read(b.PlanTree(), ".fw/amending", 256)
			if err != nil || string(marker) != spec.Order {
				return b, errors.New("规划工作树已被占用")
			}
		} else if !os.IsNotExist(e) {
			return b, e
		}
		if e = writeOnce(b.PlanTree()+"/.fw", "amending", []byte(spec.Order)); e != nil {
			return b, e
		}
		if e = os.MkdirAll(b.DraftDir(), 0700); e != nil {
			return b, e
		}
		for name, data := range map[string][]byte{"request.txt": []byte(b.Request), "instructions.md": []byte(planning + designPlanning + revisionPrompt), "project.json": task.JSON(old.Project)} {
			if e = writeOnce(b.PlanTree()+"/.fw", name, data); e != nil {
				return b, e
			}
		}
		if e = writeOnce(b.DraftDir(), "task.md", []byte(old.Raw)); e != nil {
			return b, e
		}
	}
	if len(b.Sites) == 0 && old.Settings != "" {
		b.Sites = map[string]Site{"main": {Root: old.Root, Config: old.Settings, Project: old.Project}}
	}
	b.Previous, b.Amendment = spec.Brief, request
	b.Base, b.Developer, b.Unattended = old, old.Developer.Door, false
	if e = writeOnce(filepath.Join(home, "drafts", id), b.Digest()+".brief", task.JSON(b)); e != nil {
		return b, e
	}
	return b, nil
}

func (b Brief) FeedbackFor(version, note string) []byte {
	v := map[string]any{"version": version, "feedback": note}
	if b.Amendment != "" {
		v["revision"] = revisionPrompt + " 如果确需改为多次交付，另写 .fw/draft/split.json，逐个文件分配已有改动，格式 [{\"path\":\"相对路径\",\"block\":\"B2\"}]，没有改动也要写空列表。" + b.mapInstructions()
		v["prior"] = b.Base.Raw
		v["answers"] = b.Base.Answers
		v["request"] = b.Amendment
	}
	return task.JSON(v)
}

func (b Brief) validateRevision(p agreement.Page, d Draft) error {
	if b.Amendment == "" {
		if len(d.Changes) > 0 {
			return errors.New("首版不能指定改动表")
		}
		return nil
	}
	prior, e := b.Base.Page()
	if e != nil {
		return e
	}
	rank := map[string]int{"小": 1, "中": 2, "大": 3, "超大": 4}
	if rank[p.Size] < rank[prior.Size] {
		return errors.New("修订时不能调低已经批准的大小")
	}
	if p.Output != prior.Output && !(prior.Output == "代码" && p.Output == "总图" && b.Base.Part == nil) {
		return errors.New("修订不能更改交付物类型")
	}
	if prior.Hash == p.Hash && digest(d.Design) == digest(b.Base.designChoice()) {
		return errors.New("尚未修订约定")
	}
	return agreement.ConfirmChanges(prior, p, d.Changes)
}

// The human grant is durable before this stage. A crash can leave either
// the old text or the new text; a third version is never overwritten.
func replacePage(o, old Order) error {
	root, e := os.OpenRoot(o.Tree)
	if e != nil {
		return e
	}
	defer root.Close()
	meta, e := root.Lstat(".fw")
	if e != nil || !meta.IsDir() {
		return errors.New("开发目录中的 .fw 不可用")
	}
	draft := ".fw/.approved-" + task.Token()
	f, e := root.OpenFile(draft, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return e
	}
	defer root.Remove(draft)
	_, e = f.WriteString(o.Raw)
	if e = errors.Join(e, f.Sync(), f.Close()); e != nil {
		return e
	}
	const dst = ".fw/task.md"
	seen, e := evidence.Read(o.Tree, dst, 1<<20)
	if e != nil {
		return e
	}
	if bytes.Equal(seen, []byte(o.Raw)) {
		return nil
	}
	if !bytes.Equal(seen, []byte(old.Raw)) {
		return fmt.Errorf("现有 %s 不属于上一版，未覆盖", dst)
	}
	return root.Rename(draft, dst)
}
func (b Brief) installRevision(ctx context.Context, home string, v Proposal, g Grant) (task.Spec, error) {
	var none task.Spec
	o := v.Order
	if g.Automatic || o.Parent != b.Base.Digest() || o.Version != b.Base.Version+1 || o.Automatic {
		return none, errors.New("修订版需要重新确认")
	}
	o.Decisions = g.Choices
	old, e := ancestor(home, o)
	if e != nil {
		return none, e
	}
	if err := o.Folder.Live(ctx, home, project.Git{Dir: o.Root}, o.Commit); err != nil {
		return none, err
	}
	if err := (project.Git{Dir: o.Root}).Verify(ctx, o.Commit, o.Tree); err != nil {
		return none, err
	}
	// Changing a live client's program would require a registered handoff.
	if digest(old.Developer) != digest(o.Developer) {
		return none, errors.New("不能在修订约定时更换正在运行的开发客户端或档位")
	}
	spec, e := o.Spec()
	if e != nil {
		return none, e
	}
	if e = o.attach(home); e != nil {
		return none, e
	}
	if _, e = Seal(home, o); e != nil {
		return none, e
	}
	if e = replacePage(o, old); e != nil {
		return none, e
	}
	return spec, nil
}
