package flow

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/project"
	"github.com/ckanner/flywheel/internal/report"
	"github.com/ckanner/flywheel/internal/seat"
	"github.com/ckanner/flywheel/internal/sre"
	"github.com/ckanner/flywheel/internal/task"
)

// Messages are evidence only. No control operation or acknowledgement is
// represented in this format, even when a sender mentions a button by name.
type Material struct {
	Actor                         string `json:",omitempty"`
	Source, Identity, Event, Text string
	Resolved                      bool            `json:",omitempty"`
	Episode                       json.RawMessage `json:",omitempty"`
}

func (m Material) Valid() bool {
	if !slices.Contains([]string{"alert", "thread", "issue", "user", "lark"}, m.Source) || !textPresent(m.Event) || !textPresent(m.Identity) || report.Clean(m.Event) != m.Event || report.Clean(m.Identity) != m.Identity || len(m.Event) > 1024 || len(m.Identity) > 2048 || len(m.Text) > 256<<10 || len(m.Episode) > 1<<20 || (!textPresent(m.Text) && len(m.Episode) == 0) {
		return false
	}
	if m.Actor != "" && (m.Source != "lark" || !textPresent(m.Actor) || len(m.Actor) > 128 || report.Clean(m.Actor) != m.Actor) {
		return false
	}
	if m.Source != "alert" {
		return len(m.Episode) == 0 && !m.Resolved
	}
	var v struct {
		EpisodeID string
		Status    string
	}
	return task.DecodeInput(m.Episode, &v) == nil && v.EpisodeID == m.Identity && (v.Status == "resolved") == m.Resolved
}
func textPresent(s string) bool {
	return strings.TrimSpace(s) != "" && utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

// forClient leaves delivery and attribution IDs in the local archive.
// The same participant gets a stable alias only within one root topic.
func (m Material) forClient() Material {
	if m.Source != "lark" {
		return m
	}
	alias := func(kind, raw string) string {
		return kind + "-" + digest([]string{m.Identity, kind, raw})[:20]
	}
	if m.Actor != "" {
		m.Actor = alias("participant", m.Actor)
	}
	m.Event = alias("message", m.Event)
	m.Identity = alias("topic", m.Identity)
	return m
}

func (m Material) ID() string        { return digest(m) }
func objects(home, id string) string { return filepath.Join(home, "investigations", id) }
func SaveMaterial(home, id string, m Material) (string, error) {
	if !m.Valid() || !filepath.IsLocal(id) || id == "." || filepath.Base(id) != id {
		return "", errors.New("调查材料来源、范围或格式无效")
	}
	m.Text = report.Clean(m.Text)
	if len(m.Episode) > 0 {
		if report.Clean(string(m.Episode)) != string(m.Episode) {
			return "", errors.New("请先去掉告警中的敏感内容")
		}
	}
	return m.ID(), writeOnce(objects(home, id), m.ID()+".message", task.JSON(m))
}
func archived[T any](dir, id, suffix string) (T, error) {
	var v T
	if !hashID(id) {
		return v, errors.New("存档编号无效")
	}
	data, e := evidence.Read(dir, id+suffix, task.JSONLimit)
	if e != nil {
		return v, e
	}
	if task.DecodeInput(data, &v) != nil || digest(v) != id {
		return v, errors.New("存档内容和编号不一致")
	}
	return v, nil
}
func ReadMaterial(home, id, hash string) (Material, error) {
	v, e := archived[Material](objects(home, id), hash, ".message")
	if e == nil && !v.Valid() {
		e = errors.New("材料已失效")
	}
	return v, e
}

type SearchRequest struct {
	Request, Ref, Scope, Investigator string
	Fault                             bool
	Initial                           *Material
}

func (p Prepare) Investigate(ctx context.Context, in SearchRequest) (task.Spec, error) {
	var s task.Spec
	if in.Fault || in.Initial != nil && in.Initial.Source == "alert" {
		if _, e := sre.Require(p.Home); e != nil {
			return s, e
		}
	}
	g, e := project.Repository(ctx, p.Root)
	if e != nil {
		return s, e
	}
	cfg, e := seat.LoadConfig(p.Home)
	if e != nil {
		return s, e
	}
	v := task.Study{Fault: in.Fault, Investigator: cfg.Select("codex", "gpt-6.3-astra", "high")}
	v.Investigator.NextModel, v.Investigator.NextEffort = v.Investigator.Model, "xhigh"
	peer := cfg.Select("claude", "claude-opus-5-5", "high")
	switch in.Investigator {
	case "", "codex":
	case "claude":
		v.Investigator = peer
		peer = cfg.Select("codex", "gpt-6.2-sol", "high")
	default:
		return s, errors.New("调查会话请选择 codex 或 claude")
	}
	q := task.Inquiry{Kind: "investigate", Request: strings.TrimSpace(in.Request), Scope: in.Scope, Ref: cmp.Or(in.Ref, "HEAD"), Reviewer: peer, Study: &v}
	q.Commit, e = g.InspectRef(ctx, q.Ref)
	if e != nil {
		return s, e
	}
	if in.Initial != nil {
		v.Source, e = SaveMaterial(p.Home, p.ID, *in.Initial)
		if e != nil {
			return s, e
		}
		if in.Initial.Source == "alert" {
			v.Fault = true
		}
	}
	name := []rune(strings.Join(strings.Fields(q.Request), " "))
	limits := cfg.Limits.Filled()
	s = task.Spec{Limits: &limits, Inquiry: &q, Main: g.Dir, Tree: filepath.Join(p.Home, "work", p.ID, "inspect"), Base: q.Commit, Dev: v.Investigator, Name: string(name[:min(len(name), 24)]), Segments: 1}
	if e = validateStudy(p.Home, p.ID, s); e != nil {
		return s, e
	}
	if _, e = g.Material(ctx, q.Commit, q.Scope); e != nil {
		return s, e
	}
	return s, os.MkdirAll(s.Tree, 0700)
}
func validateStudy(home, id string, s task.Spec) error {
	q := s.Inquiry
	if q == nil || q.Study == nil || q.Kind != "investigate" || !textPresent(q.Request) || report.Clean(q.Request) != q.Request || len(q.Request) > 16<<10 || !evidence.ObjectID(q.Commit) || q.Base != "" || q.Author != "" ||
		s.Tree != filepath.Join(home, "work", id, "inspect") || !filepath.IsAbs(s.Main) || s.Base != q.Commit || s.Order != "" || s.Brief != "" || s.Segments != 1 ||
		len(slices.Concat(s.Plan.Command, s.Check, s.Review, s.Verify, s.Appeal)) != 0 || s.Team != nil ||
		digest(s.Dev) != digest(q.Study.Investigator) || s.Dev.Door == q.Reviewer.Door {
		return errors.New("调查必须只读、独立复核并固定版本")
	}
	for _, c := range []task.Client{s.Dev, q.Reviewer} {
		if !slices.Contains([]string{"codex", "claude"}, c.Door) || !c.Native || c.Model == "" || len(c.Command) != 1 || c.Command[0] == "" || c.Agent != nil {
			return errors.New("调查或复核的原生客户端无效")
		}
	}
	if q.Study.Source != "" {
		m, e := ReadMaterial(home, id, q.Study.Source)
		if e != nil {
			return e
		}
		if m.Source == "alert" && !q.Study.Fault {
			return errors.New("告警必须按故障核对")
		}
	}
	return nil
}

type Paper struct {
	Version                          int
	Instance, Spec, Snapshot, Author string
	Answer                           report.Finding
}

func (x Paper) ID() string { return digest(x) }
func (x Paper) Save(dir string) error {
	return writeOnce(filepath.Join(dir, "papers"), x.ID()+".json", task.JSON(x))
}
func LoadPaper(dir, id string) (Paper, error) {
	return archived[Paper](filepath.Join(dir, "papers"), id, ".json")
}

type Judgment struct {
	Paper, Reader string
	Review        report.Review
}

func (x Judgment) ID() string { return digest(x) }
func (x Judgment) Save(dir string) error {
	return writeOnce(filepath.Join(dir, "papers"), x.ID()+".review", task.JSON(x))
}
func LoadJudgment(dir, id string) (Judgment, error) {
	return archived[Judgment](filepath.Join(dir, "papers"), id, ".review")
}
func (x Paper) Check(q *task.Inquiry, instance string, r report.Record, files project.Material) error {
	if q == nil || q.Study == nil || x.Instance != instance || x.Spec != q.Digest() || x.Author != q.Study.Investigator.Door || x.Version < 1 || x.Snapshot != r.Digest() ||
		r.Fault != q.Study.Fault || r.Question != q.Request || r.Commit != q.Commit {
		return errors.New("报告、现场和任务版本不符")
	}
	return r.Validate(x.Answer, files)
}
func saveScene(dir string, r report.Record) error {
	return writeOnce(filepath.Join(dir, "scenes"), r.Digest()+".json", task.JSON(r))
}
func LoadScene(dir, id string) (report.Record, error) {
	return archived[report.Record](filepath.Join(dir, "scenes"), id, ".json")
}

type StudyInput struct {
	Instance, Spec, Retry string
	Prior                 task.Investigation
}

func (i StudyInput) Key() string { return digest(i) }
func StartStudy(q task.Inquiry) task.Investigation {
	v := task.Investigation{Phase: task.Collect}
	if q.Study.Source != "" {
		v.Pending = []string{q.Study.Source}
	}
	return v
}
func (i StudyInput) Client(q task.Inquiry) task.Client {
	switch i.Prior.Stage() {
	case "report-review":
		return q.Reviewer
	case "facts":
		return task.Client{}
	}
	c := q.Study.Investigator
	if i.Prior.Strong {
		return c.Stronger()
	}
	return c
}
func (i StudyInput) Same(q task.Inquiry) error {
	if q.Study == nil || i.Spec != q.Digest() || !task.ValidInstance(i.Instance) || !i.Prior.Active() {
		return errors.New("调查阶段已过期")
	}
	if i.Prior.Stage() == "report-review" && !hashID(i.Prior.Paper) {
		return fmt.Errorf("没有第 %d 版报告", i.Prior.Generation)
	}
	return nil
}
