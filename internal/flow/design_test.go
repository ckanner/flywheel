package flow

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/design"
	"github.com/ckanner/flywheel/internal/seat"
	"github.com/ckanner/flywheel/internal/task"
)

func TestDesignOnlyGrantAndReuse(t *testing.T) {
	p := trial(t, "")
	dir := t.TempDir()
	page := design.Page{ID: "P1", Title: "金额", Empty: "a.png", Working: "b.png", Error: "c.png", Done: "d.png"}
	m := design.Manifest{Source: "stitch", Audience: "读者", Goal: "看到金额", Entry: "index.html", Pages: []design.Page{page}}
	for i, name := range []string{"a.png", "b.png", "c.png", "d.png"} {
		img := image.NewRGBA(image.Rect(0, 0, 36, 36))
		img.Set(i, 1, color.White)
		var data bytes.Buffer
		check(t, png.Encode(&data, img))
		put(t, dir, name, data.String())
	}
	put(t, dir, "index.html", "<!doctype html><button>显示金额</button>")
	put(t, dir, "design.json", string(task.JSON(m)))
	art, e := design.Import(p.Home, dir, false)
	check(t, e)
	p.DesignID = art.ID()
	ctx := t.Context()
	spec, e := p.Begin(ctx, "只交金额稿件", "claude", "codex", true)
	check(t, e)
	b, e := LoadBrief(p.Home, p.ID, spec)
	check(t, e)
	const raw = `# 金额稿件
原话：只交金额稿件
交：设计稿
大小：中
样子：要出稿
## 要做
- R1 确认金额
## 不做
- N1 不实现
## 验收
- A1 [评审] 读者看得到金额 （R1）
`
	put(t, b.DraftDir(), "task.md", raw)
	if _, e := b.ReadDraft(); e == nil {
		t.Fatal("draft accepted without artwork")
	}
	c := design.Choice{ID: art.ID(), Compare: []design.Pair{}, Responses: []design.Response{}}
	root := p.Home + "/tasks/" + p.ID
	i := PlanInput{Instance: task.Token(), Brief: spec.Brief, Round: 1}
	submit := func() {
		put(t, b.DraftDir(), "design.json", string(task.JSON(c)))
		d, e := b.ReadDraft()
		check(t, e)
		check(t, b.Freeze(root, d))
		i.Draft = d.Digest()
	}
	submit()
	j := Job{Input: Input{Instance: i.Instance}, Home: p.Home, User: p.User, Dir: root, Source: spec.Tree, Out: root + "/out", Binary: "/bin/fw", Spec: spec}
	n := 0
	j.ask = func(ctx context.Context, r seat.Request, schema []byte) (seat.Reply, error) {
		n++
		if n == 1 {
			if r.Role != "design" || r.Client.Door != "codex" || r.Client.Effort != "high" {
				t.Fatal("wrong design reviewer", r.Client)
			}
			if _, e := os.Stat(r.Tree + "/.fw/proof/design-d.png"); e != nil {
				t.Fatal(e)
			}
			if _, e := os.Stat(r.Tree + "/.fw/proof/design-index.html"); !os.IsNotExist(e) {
				t.Fatal("reviewer received executable material")
			}
			v := design.Critique{Pages: []design.Note{{ID: "P1", Interaction: "清晰", Copy: "可读", API: "有金额", Suggestions: []string{"补单位"}}}}
			return seat.Reply{Session: "art", Body: task.JSON(v)}, nil
		}
		if r.Role != "review" || r.Session != "" {
			t.Fatal("roles not isolated")
		}
		v := PlanReply{Rows: []PlanRow{{"范围", "金额稿件", "范围明确", false}, {"取舍", "不实现", "只交稿", false}, {"R1", "确认金额", "准确", false}, {"A1", "读者看得到金额", "可验", false}}, Advice: []string{}}
		return seat.Reply{Session: "contract", Body: task.JSON(v)}, nil
	}
	first, e := j.RunPlan(ctx, b, i)
	check(t, e)
	if n != 1 || first.Design == nil || len(first.Blocks) != 1 || !strings.Contains(first.Blocks[0], "补单位") {
		t.Fatal("design not reviewed first", first)
	}
	check(t, first.Save(root))
	i.Round++
	i.Prior = first.ID()
	c.Responses = []design.Response{{Issue: "P1.1", Decision: "不采纳", Reason: "金额旁已有符号"}}
	if e := os.WriteFile(b.DraftDir()+"/design.json", task.JSON(c), 0600); e != nil {
		t.Fatal(e)
	}
	if b.Live(i.Draft) == nil {
		t.Fatal("changed decisions treated as live")
	}
	submit()
	j.Out = root + "/second"
	r, e := j.RunPlan(ctx, b, i)
	check(t, e)
	if n != 2 || len(r.Blocks) > 0 {
		t.Fatal("expected separate plan answer", r)
	}
	check(t, r.Save(root))
	if _, e := b.Proposal(p.Home, r, true, ""); e == nil {
		t.Fatal("automatic signature")
	}
	v, e := b.Proposal(p.Home, r, false, "")
	check(t, e)
	g := Grant{Instance: i.Instance, Brief: spec.Brief, Report: r.ID(), Version: i.Draft, Revision: r.Revision, ChoiceID: v.Revision}
	build, e := b.Install(ctx, p.Home, root, g)
	check(t, e)
	_, e = b.Install(ctx, p.Home, root, g)
	check(t, e)
	spec.Activate(&build)
	o, e := Load(p.Home, p.ID, spec)
	check(t, e)
	if o.SignedID() != art.ID() || o.Examiners != nil {
		t.Fatal("signed non-artifact")
	}
	if _, e := os.Lstat(o.Tree + "/.fw"); !os.IsNotExist(e) {
		t.Fatal("development mounted on signature")
	}
	p.ID = "Next"
	p.DesignID = ""
	second, e := p.Begin(ctx, "接着做", "claude", "codex", false)
	check(t, e)
	next, e := LoadBrief(p.Home, p.ID, second)
	check(t, e)
	if _, e := next.bound(p.Home, o.SignedID()); e == nil {
		t.Fatal("implicit access to another project's files")
	}
	check(t, next.BindDesign(p.Home, o.SignedID()))
	_, e = next.bound(p.Home, o.SignedID())
	check(t, e)
}
