// Package flow connects approved inputs to the judge's registered jobs.
// It cannot change a live task or adopt its own result.
package flow

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/atlas"
	"github.com/ckanner/flywheel/internal/design"
	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/project"
	"github.com/ckanner/flywheel/internal/seat"
	"github.com/ckanner/flywheel/internal/task"
)

type Order struct {
	Peers                                       []Peer             `json:",omitempty"`
	Folder                                      *project.Folder    `json:",omitempty"`
	Settings, SplitFrom, Initial                string             `json:",omitempty"`
	Map                                         *ProjectMap        `json:",omitempty"`
	Part                                        *atlas.Link        `json:",omitempty"`
	Compared                                    *Compared          `json:",omitempty"`
	FromReport                                  *task.ReportLink   `json:",omitempty"`
	Design                                      *design.Signed     `json:",omitempty"`
	Examiners                                   *Examiners         `json:",omitempty"`
	Limits                                      *task.Limits       `json:",omitempty"`
	Origin                                      string             `json:",omitempty"`
	Answers                                     []Answer           `json:",omitempty"`
	Changes                                     []agreement.Change `json:",omitempty"`
	ReviewID                                    string             `json:",omitempty"`
	Task, Root, Tree, Commit, Base, Target, Raw string
	Project                                     agreement.Project
	Before                                      evidence.Before
	Decisions                                   map[string]string
	Permission                                  agreement.Permission
	Automatic                                   bool
	Version                                     int
	Parent                                      string
	Developer, Reviewer                         task.Client
}

func (o Order) Digest() string { return agreement.Digest(string(task.JSON(o))) }
func (o Order) Page() (agreement.Page, error) {
	p, e := agreement.Parse(o.Raw)
	if e != nil {
		return p, e
	}
	if f := o.Folder; f != nil && (!filepath.IsAbs(f.Dir) || !hashID(f.Seal) || f.Commit != o.Commit || o.Origin != "" || o.Target != "main" || o.Project.Git.From != "main" || len(o.Project.Paths.Bring) != 0) {
		return p, errors.New("文件夹的来源和起点不符")
	}
	if o.Initial != "" && (o.Part == nil || !evidence.ObjectID(o.Initial)) || o.SplitFrom != "" && (o.Map == nil || !evidence.ObjectID(o.SplitFrom)) {
		return p, errors.New("移交基线或归属不符")
	}
	if e = o.Compared.check(p); e != nil {
		return p, e
	}
	if e = p.CheckProject(o.Project); e != nil {
		return p, e
	}
	if o.Version < 1 || !evidence.ObjectID(o.Base) || !evidence.ObjectID(o.Commit) || o.Task == "" || !filepath.IsAbs(o.Root) || !filepath.IsAbs(o.Tree) || o.Root == o.Tree || o.Target == "" {
		return p, errors.New("批准需要版本、任务、基线、独立工作树和交付分支")
	}
	if (o.Version == 1) != (o.Parent == "") || o.Parent != "" && !hashID(o.Parent) {
		return p, errors.New("上次批准的版本缺失或编号不符")
	}
	if err := o.repairRule(p); err != nil {
		return p, err
	}
	if err := o.Design.Validate(p); err != nil {
		return p, err
	}
	if err := o.checkPeers(p); err != nil {
		return p, err
	}
	if err := o.validateMembership(p); err != nil {
		return p, err
	}
	if o.Map != nil {
		if o.Automatic || o.Examiners != nil || !hashID(o.ReviewID) {
			return p, errors.New("总图必须经评审后由你确认")
		}
		return p, o.Map.Confirm(o.Decisions)
	}
	if p.Output == "设计稿" {
		if o.Version != 1 || o.Automatic || o.Examiners != nil || len(o.Decisions) > 0 || len(p.Questions) > 0 || !hashID(o.ReviewID) {
			return p, errors.New("只交稿须独立审稿后由你签收")
		}
		return p, nil
	}
	if (o.Developer.Door == "agy") != (o.Developer.Agent != nil) || o.Developer.Door == "agy" && p.Difficulty != "日常" || o.Reviewer.Agent != nil {
		return p, errors.New("开发端的项目钩子与档位不符")
	}
	if o.Developer.Door == o.Reviewer.Door {
		return p, errors.New("开发和评审必须来自不同的提供方")
	}
	for _, c := range []task.Client{o.Developer, o.Reviewer} {
		if _, err := seat.For(c.Door); err != nil {
			return p, err
		}
		if !c.Native || len(c.Command) != 1 || strings.TrimSpace(c.Command[0]) == "" {
			return p, errors.New("缺少原生客户端")
		}
	}
	if e = o.checkExaminers(p); e != nil {
		return p, e
	}
	if _, e = o.numbers("", p); e != nil {
		return p, e
	}
	if e = o.Before.Confirm(p, o.Base, o.Decisions); e != nil {
		return p, e
	}
	if len(p.Questions) > 0 {
		return p, errors.New("还有待选项，先修订约定")
	}
	if o.Automatic && (o.Version != 1 || len(o.Before.Questions) != 0 || len(o.Decisions) != 0 || !p.CanStart(o.Project, o.Permission)) {
		return p, errors.New("这份约定需要先批准")
	}
	return p, nil
}
func (o Order) Spec() (task.Spec, error) {
	p, err := o.Page()
	if err != nil {
		return task.Spec{}, err
	}
	return task.Spec{FromReport: o.FromReport, Limits: o.Limits, Order: o.Digest(), Base: o.Base, Main: o.Root, Tree: o.Tree, Name: p.Title, Segments: max(1, len(p.Segments)), Dev: o.Developer}, nil
}

var hashID = regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString

func writeOnce(dir, name string, raw []byte) error {
	if len(raw) > task.JSONLimit {
		return errors.New("结果过大，未写入")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".new-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(raw); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	path := filepath.Join(dir, name)
	if err = os.Link(f.Name(), path); os.IsExist(err) {
		old, e := evidence.Read(dir, name, task.JSONLimit)
		if e == nil && bytes.Equal(old, raw) {
			return nil
		}
		return fmt.Errorf("%s 已存在，内容不符", path)
	}
	return err
}
func Seal(home string, o Order) (string, error) {
	if _, err := o.Page(); err != nil {
		return "", err
	}
	id := o.Digest()
	return id, writeOnce(filepath.Join(home, "orders"), id+".json", task.JSON(o))
}
func approvedOrder(home, rev string) (Order, error) {
	spec := task.Spec{Order: rev}
	var o Order
	if !hashID(spec.Order) {
		return o, errors.New("批准编号无效")
	}
	raw, err := evidence.Read(filepath.Join(home, "orders"), spec.Order+".json", task.JSONLimit)
	if err != nil {
		return o, err
	}
	if agreement.Digest(string(raw)) != spec.Order || json.Unmarshal(raw, &o) != nil {
		return o, errors.New("批准文件已改变")
	}
	if o.Digest() != rev {
		return o, errors.New("批准文件含未知字段")
	}
	_, e := o.Page()
	return o, e
}
func Load(home, taskID string, spec task.Spec) (Order, error) {
	o, err := approvedOrder(home, spec.Order)
	if err != nil {
		return o, err
	}
	actual, e := o.Spec()
	if e != nil {
		return o, e
	}
	if !spec.Independent() {
		return o, errors.New("开发和评审必须来自不同提供方")
	}
	if digest(o.FromReport) != digest(spec.FromReport) || o.Task != taskID || actual.Order != spec.Order || actual.Base != spec.Base || actual.Tree != spec.Tree || actual.Main != spec.Main || actual.Segments != spec.Segments || actual.Name != spec.Name || !bytes.Equal(task.JSON(actual.Limits), task.JSON(spec.Limits)) || !bytes.Equal(task.JSON(actual.Dev), task.JSON(spec.Dev)) {
		return o, errors.New("任务规格和批准不符")
	}
	return o, nil
}

type Input struct {
	Retry                  string         `json:",omitempty"`
	Allowance              *int           `json:",omitempty"`
	Transfer               *task.Transfer `json:",omitempty"`
	Order, Instance, Stage string
	Key                    []string
	Reports                map[string]task.Certificate
	Dispute                *task.Request `json:",omitempty"`
}

func (i Input) Identity() string         { return strings.Join(i.Key, "/") }
func (i Input) Slot(stage string) string { return i.Key[0] + "/" + i.Key[1] + "/" + stage }
func (i Input) Valid() bool {
	if !slices.Contains([]string{"check", "review", "verify", "appeal", "integrate"}, i.Stage) || !hashID(i.Order) || !task.ValidInstance(i.Instance) || len(i.Key) != 5 || !evidence.ObjectID(i.Key[2]) || !hashID(i.Key[3]) {
		return false
	}
	if !positive(i.Key[0]) || !positive(i.Key[1]) || i.Key[4] == "" {
		return false
	}
	if p := i.Transfer; i.Stage == "integrate" {
		return p != nil && i.Dispute == nil && p.NeedsCheck() && i.Key[2] == p.Tree && i.Key[4] == p.Head && evidence.ObjectID(p.Head) && evidence.ObjectID(p.Code)
	} else if p != nil {
		return false
	}
	return (i.Stage == "check" || i.Stage == "review") && positive(i.Key[4]) && i.Dispute == nil || (i.Stage == "appeal" || i.Stage == "verify") && i.Dispute != nil && i.Dispute.ID != "" && i.Dispute.Issue != ""
}

var positive = regexp.MustCompile(`^[1-9][0-9]*$`).MatchString
