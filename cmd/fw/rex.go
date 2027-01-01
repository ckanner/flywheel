package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/flow"
	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/kind"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/project"
	"github.com/ckanner/flywheel/internal/seat"
	"github.com/ckanner/flywheel/internal/task"
	rexplugin "github.com/ckanner/flywheel/plugins/rex/flywheel"
)

// Keep the native picker a projection. Lua receives labels and opaque keys,
// not file names to write or an executable assembled from client output.
type paletteAction struct {
	Key     string `json:"key"`
	Title   string `json:"title"`
	Note    string `json:"note"`
	Badge   string `json:"badge"`
	Prompt  string `json:"prompt,omitempty"`
	Confirm string `json:"confirm,omitempty"`
	args    []string
}
type paletteItem struct {
	ID       string          `json:"id"`
	Title    string          `json:"title"`
	Status   string          `json:"status"`
	Badge    string          `json:"badge"`
	Question string          `json:"question"`
	Version  string          `json:"version"`
	Actions  []paletteAction `json:"actions"`
	missing  bool
}

func (r *paletteItem) add(label string, argv ...string) *paletteAction {
	r.Actions = append(r.Actions, paletteAction{Key: agreement.Digest(string(task.JSON(argv)))[:24], Title: label, args: argv})
	return &r.Actions[len(r.Actions)-1]
}
func (r *paletteItem) addResume(b *task.Blocked, limits *task.Limits, confirm string) {
	if b != nil && b.Kind == task.Budget {
		r.Question = providerText(b)
		r.add(renewBudgetLabel, "resume").Confirm = budgetPrompt(limits)
		return
	}
	r.add("继续", "resume").Confirm = confirm
}

func paletteRow(id, inst, scope string, c task.Spec, s *task.State, missing bool) *paletteItem {
	if s == nil || s.Gate == nil || s.Stopped || s.Finished() {
		return nil
	}
	c.Activate(s.CurrentBuild)
	if c.Version() == "" {
		return nil
	}
	g := s.Gate
	// A closed Rex block may keep its process alive for Undo. Use the
	// judge's observation even during that grace period.
	missing = missing || slices.Contains(s.Held, "run")
	r := &paletteItem{ID: id, Title: id + " · " + c.Name, Status: s.Line, Question: s.Line, Version: pageVersion(inst, c.Version(), s), missing: missing}
	if missing {
		r.Badge = "面板已关闭"
		r.add("找回面板", "find")
		return r
	}
	if scope == "quota" {
		r.Question = "额度与使用情况 · " + id
		if u := s.Usage; u != nil {
			r.Status = fmt.Sprintf("规划 %d 轮 · 开发 %d 轮 · 后台回复 %d 次", u.PlanTurns, u.Turns, u.Calls)
		}
		for _, door := range []string{"codex", "claude", "agy"} {
			if meter, ok := s.Meters[door]; ok {
				r.Status += " · " + door + " " + meter.Capacity.String()
			}
		}
		if s.Service != nil {
			r.Badge = "需要处理"
			r.Question = providerText(s.Service)
			if s.Service.Kind == task.Quota || s.Service.Kind == task.Auth {
				r.add("重新查询", "resume")
			} else {
				r.addResume(s.Service, c.Limits, "")
			}
			return r
		}
		if g.Quota {
			r.Badge = "等额度"
			r.add("额度已恢复", "quota", "back").Confirm = "已在官方客户端确认可用，继续？"
		} else {
			r.add("等额度恢复", "quota", "out").Confirm = "暂停新工作，等待额度恢复？"
		}
		return r
	}
	if scope == "pause" || g.Paused || len(s.Held) > 0 {
		for _, pane := range []struct{ role, name string }{{"dev", "开发"}, {"plan", "规划"}} {
			if slices.Contains(s.Held, pane.role) {
				r.Badge = "会话已关闭"
				r.add("重开"+pane.name+"会话", "reopen", pane.role).Confirm = "重新打开" + pane.name + "会话？"
			}
		}
		if len(r.Actions) > 0 {
			r.add("查看完整面板", "find")
		} else if g.Paused || len(s.Held) > 0 {
			r.addResume(s.Service, c.Limits, "已核实当前暂停原因，继续？")
		} else {
			r.add("暂停", "pause")
		}
		return r
	}
	if g.Wait != nil && g.Wait.Kind == "deliver" && s.Shelved == g.Wait.ID && !g.Quota && !s.Planning() {
		return nil
	}
	if u := s.Study; u != nil && (u.Phase == task.Unreviewed || u.Phase == task.Interrupted) {
		r.Badge = "待复查"
		r.add("继续调查", "retry-study", studyKey(u), "resume")
		r.add("新开调查会话", "retry-study", studyKey(u), "fresh").Confirm = "保留全部证据，换一个新会话？"
		return r
	}
	if !s.Needs && g.Wait == nil && !g.Quota {
		return nil
	}
	if g.Quota {
		r.add("额度已恢复", "quota", "back").Confirm = "确认恢复？"
		return r
	}
	if w := g.Wait; !s.Planning() && w != nil {
		n := task.Num(w.ID)
		switch w.Kind {
		case "question":
			q := s.Question
			r.Question = q.Question
			r.Status = q.Why
			for _, o := range q.Options {
				a := r.add(o.Text, "answer", n, o.Key)
				a.Note = o.Effect
				if o.Kind == "contract" {
					a.Title += " · 要改约定"
				}
				if q.Recommend != "" && q.Recommend == o.Key {
					a.Badge = "推荐"
				}
			}
			r.add("说一句别的", "answer", n).Prompt = "你的决定"
		case "stuck":
			r.add("给开发一句话", "decide", n, "keep").Prompt = "接下来怎么做"
		case "dispute":
			r.Status = s.Dispute.Evidence
			r.add("听开发", "decide", n, "dev")
			r.add("听评审", "decide", n, "review")
		}
	}
	r.add("查看完整面板", "find")
	return r
}
func paletteRead(dir, file string, v any) error {
	return readPaletteFile(dir, file, v, evidence.Read)
}

func readPaletteFile(dir, file string, v any, read func(string, string, int64) ([]byte, error)) error {
	// The child publishes its live projection by rename. A concurrent
	// replacement is not an identity mismatch. Reopen within the same
	// bounds, keeping mailbox, spec and caller identity checks strict.
	b, err := read(dir, file, task.JSONLimit)
	for retry := 0; file == "state.json" && errors.Is(err, evidence.ErrReplaced) && retry < 2; retry++ {
		b, err = read(dir, file, task.JSONLimit)
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}
func paletteTask(home, id, server, scope string) (*paletteItem, error) {
	if !filepath.IsLocal(id) || filepath.Base(id) != id || id == "." {
		return nil, errors.New("任务编号无效")
	}
	dir := filepath.Join(home, "tasks", id)
	st, e := os.Lstat(dir)
	if e != nil || !st.IsDir() {
		return nil, errors.New("没有可用任务目录")
	}
	var s task.State
	var spec task.Spec
	var instance string
	var h host.Host
	for _, f := range []struct {
		name  string
		value any
	}{{"spec.json", &spec}, {"mailbox.json", &instance}, {"host.json", &h}, {"state.json", &s}} {
		if e = paletteRead(dir, f.name, f.value); e != nil {
			return nil, e
		}
	}
	if !task.ValidInstance(instance) || h.Instance != instance || h.Task != id || h.Mode != "rex" || h.Server != server {
		return nil, nil
	}
	var run proc.RunRecord
	missing := paletteRead(dir, "run.json", &run) != nil || run.StopOnly || !run.Gen.Valid()
	if !missing {
		if e = task.Try(func() { missing = !run.Alive() }); e != nil {
			return nil, e
		}
	}
	r := paletteRow(id, instance, scope, spec, &s, missing)
	if r != nil && !r.missing && scope != "pause" && canSwitch(&s) && spec.Inquiry == nil {
		if o, e := offer(home, id, instance, spec, &s); e == nil {
			a := r.add("本任务换家", "switch", o.Key)
			a.Note = o.Summary
			a.Confirm = "确认换家？" + o.Summary
		}
	}
	return r, nil
}
func paletteList(home, server, scope string) ([]paletteItem, error) {
	out := []paletteItem{}
	entries, e := os.ReadDir(filepath.Join(home, "tasks"))
	if os.IsNotExist(e) {
		return out, nil
	}
	if e != nil {
		return nil, e
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		row, e := paletteTask(home, entry.Name(), server, scope)
		if e != nil {
			fmt.Fprintf(os.Stderr, "%s 无法读取，%v\n", entry.Name(), e)
			continue
		}
		if row != nil {
			out = append(out, *row)
		}
	}
	slices.SortStableFunc(out, func(a, b paletteItem) int {
		if a.missing == b.missing {
			return strings.Compare(a.ID, b.ID)
		}
		if a.missing {
			return -1
		}
		return 1
	})
	return out, nil
}
func paletteAct(home, server string, a []string) error {
	scope, id, version, key, input := a[0], a[1], a[2], a[3], a[4]
	row, e := paletteTask(home, id, server, scope)
	if e != nil {
		return e
	}
	if row == nil || row.Version != version || row.Version == "" {
		return errOldPanel
	}
	for _, option := range row.Actions {
		if option.Key != key {
			continue
		}
		argv := append([]string{"ctl", option.args[0], id}, option.args[1:]...)
		if option.Prompt != "" {
			if strings.TrimSpace(input) == "" || len(input) > 16<<10 {
				return errors.New("需要一句话")
			}
			argv = append(argv, input)
		} else if input != "" {
			return errOldPanel
		}
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		defer cancel()
		c := exec.CommandContext(ctx, task.Self, argv...)
		c.Env = append(os.Environ(), panelEnv+"="+version)
		out, e := c.CombinedOutput()
		if e != nil {
			return fmt.Errorf("未能办理 %w %s", e, strings.TrimSpace(string(out)))
		}
		return nil
	}
	return errOldPanel
}

func installRex(args []string) error {
	parent := cmp.Or(os.Getenv("XDG_CONFIG_HOME"), filepath.Join(os.Getenv("HOME"), ".config"))
	f := flag.NewFlagSet("fw rex install", flag.ContinueOnError)
	dir := f.String("dir", "", "Rex 配置目录")
	apply := f.String("apply", "", "确认预览的摘要")
	if e := f.Parse(args); e != nil {
		return e
	}
	if f.NArg() != 0 {
		return errors.New("用法 fw rex install [--dir 目录] [--apply 预览编号]")
	}
	var entry string
	explicit := false
	f.Visit(func(v *flag.Flag) {
		if v.Name == "dir" {
			explicit = true
		}
	})
	if !explicit {
		if file := os.Getenv("REX_CONFIG"); file != "" {
			if !filepath.IsAbs(file) || filepath.Clean(file) != file || file == "/" {
				return errors.New("REX_CONFIG 需要配置文件的完整绝对路径")
			}
			*dir, entry = filepath.Split(file)
			*dir = filepath.Clean(*dir)
		} else {
			*dir = filepath.Join(parent, "rex")
		}
	}
	h := host.FromEnv()
	plan, e := (rexplugin.Config{Dir: *dir, Entry: entry, Home: task.Home, Program: task.Self, Server: h.Server, CLI: h.Rex}).Preview()
	if e != nil {
		return e
	}
	if *apply == "" {
		fmt.Print(plan.String())
		return nil
	}
	if e = plan.Apply(*apply); e != nil {
		return e
	}
	fmt.Println("配置已保存。用 rex config check 检查所选文件，核对四个飞轮动作后再用 rex config reload 加载。")
	return nil
}
func projectPath(s string) (string, error) {
	if strings.HasPrefix(s, "file:") {
		u, e := url.Parse(s)
		if e != nil || u.Scheme != "file" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Host != "" && u.Host != "localhost" && u.Host != hostName() {
			return "", errors.New("只接受本机仓库")
		}
		s = u.Path
	}
	if !filepath.IsAbs(s) {
		return "", errors.New("需要项目的绝对路径")
	}
	return filepath.Clean(s), nil
}
func hostName() string { h, _ := os.Hostname(); return h }

type pick struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

func rexEntry(a []string) error {
	task.Init("ctl", "entry")
	if len(a) == 0 {
		return errors.New("用法 fw rex install|list|kinds|begin|act")
	}
	if a[0] == "install" {
		return installRex(a[1:])
	}
	h := host.FromEnv()
	send := func(v any) error { return json.NewEncoder(os.Stdout).Encode(v) }
	switch {
	case a[0] == "kinds" && len(a) == 1:
		cfg, err := seat.LoadConfig(task.Home)
		if err != nil {
			return err
		}
		menu, err := kind.Available()
		if err != nil {
			return err
		}
		return send(picker(menu, cfg))
	case a[0] == "source" && len(a) == 2:
		root, e := projectPath(a[1])
		if e != nil {
			return e
		}
		_, e = project.Repository(context.Background(), root)
		return send(map[string]bool{"git": e == nil})
	case (a[0] == "project" || a[0] == "project-folder") && (len(a) == 2 || len(a) == 3):
		root, e := projectPath(a[1])
		if e != nil {
			return e
		}
		var apply string
		if len(a) == 3 {
			apply = a[2]
		}
		if a[0] == "project-folder" {
			g, err := project.OpenFolder(context.Background(), task.Home, root)
			if err != nil {
				return err
			}
			root = g.Dir
		}
		setup, e := flow.Configure(context.Background(), task.Home, root, apply)
		if e != nil {
			return e
		}
		return send(setup)
	case (a[0] == "begin" || a[0] == "begin-folder") && (len(a) == 4 || len(a) == 5):
		root, e := projectPath(a[1])
		if e != nil {
			return e
		}
		id := "F" + strings.SplitN(task.Token(), "-", 2)[1]
		flag := "--repo"
		if a[0] == "begin-folder" {
			flag = "--folder"
		}
		args := []string{"start", id, flag, root, "--request", a[3]}
		menu, err := kind.Available()
		if err != nil {
			return err
		}
		if len(a) == 5 {
			if a[2] != "review" {
				return errors.New("只有独立评审要说明作者")
			}
			args = append(args, "--author", a[4])
		}
		if a[2] == "decide" {
			cfg, e := seat.LoadConfig(task.Home)
			if e != nil {
				return e
			}
			if !cfg.CanDecide() || len(menu) < 2 {
				return errors.New("未开启自动判断")
			}
			if e = h.Picker(context.Background(), root, append(args, "--kind", "decide")...); e != nil {
				return e
			}
			return send(map[string]string{"task": id})
		}
		if a[2] == "auto" {
			args = append(args, "--unattended")
		} else if _, ok := menu.Find(a[2]); ok {
			args = append(args, "--kind", a[2])
		} else {
			return errors.New("未知任务种类")
		}
		c := exec.Command(task.Self, args...)
		out, e := c.CombinedOutput()
		if e != nil {
			return fmt.Errorf("无法开工 %w %s", e, strings.TrimSpace(string(out)))
		}
		return send(map[string]string{"task": id})
	case (len(a) == 2 && a[0] == "list" || len(a) == 6 && a[0] == "act") && slices.Contains([]string{"waiting", "pause", "quota"}, a[1]):
		if a[0] == "act" {
			if e := paletteAct(task.Home, h.Server, a[1:]); e != nil {
				return e
			}
			return send(map[string]bool{"ok": true})
		}
		items, e := paletteList(task.Home, h.Server, a[1])
		if e != nil {
			return e
		}
		return send(items)
	}
	return errors.New("无效的 Rex 操作")
}
