package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/ckanner/flywheel/internal/channel"
	"github.com/ckanner/flywheel/internal/flow"
	"github.com/ckanner/flywheel/internal/host"
	ghissue "github.com/ckanner/flywheel/internal/issue"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/project"
	"github.com/ckanner/flywheel/internal/sre"
	"github.com/ckanner/flywheel/internal/task"
)

type localTasks struct{ home string }

func (l localTasks) directory(a channel.Launch) string { return filepath.Join(l.home, "tasks", a.Task) }
func (l localTasks) inspect(a channel.Launch) (string, task.Spec, error) {
	dir := l.directory(a)
	var s task.Spec
	var instance string
	if info, e := os.Lstat(dir); e != nil {
		return "", s, e
	} else if !info.IsDir() {
		return "", s, errOldPanel
	}
	if paletteRead(dir, "spec.json", &s) != nil || s.Main != a.Repo || paletteRead(dir, "mailbox.json", &instance) != nil || !task.ValidInstance(instance) {
		return "", s, errOldPanel
	}
	if a.Build {
		b, err := flow.LoadBrief(l.home, a.Task, s)
		if err != nil || a.Source != "lark" || b.Unattended || b.Incoming == nil || b.Incoming.Source != "lark" || b.Incoming.ID() != a.Initial {
			return "", s, errOldPanel
		}
		return instance, s, nil
	}
	if s.Inquiry == nil || s.Inquiry.Study == nil || s.Inquiry.Study.Source != a.Initial {
		return "", s, errOldPanel
	}
	return instance, s, nil
}
func (l localTasks) invoke(ctx context.Context, repo, version string, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, task.Self, args...)
	c.Dir = repo
	c.Env = append(os.Environ(), "FW_HOME="+l.home, panelEnv+"="+version)
	// The listener does not expose clients' output or incoming material in Rex.
	c.Stdout, c.Stderr = io.Discard, io.Discard
	c.WaitDelay = time.Second
	return c.Run()
}
func (l localTasks) Open(ctx context.Context, a channel.Launch) (string, error) {
	inst, _, e := l.inspect(a)
	if e == nil || !os.IsNotExist(e) {
		return inst, e
	}
	m, e := flow.ReadMaterial(l.home, a.Task, a.Initial)
	if e != nil || m.Source != a.Source {
		return "", errOldPanel
	}
	request := issueQuestion
	if a.Source == "alert" {
		request = "查清这条告警的归属、影响和原因，核对恢复情况并给出下一步建议。"
	}
	kind, flag := "investigate", "--material"
	if a.Source == "lark" {
		request = "只读核对外部消息提出的问题，区分消息、实际观察和未知情况。"
		if a.Build {
			kind, flag, request = "build", "--chat-material", "根据外部材料提出方案，和我商量约定，等我确认。"
		}
	} else if a.Build {
		return "", errOldPanel
	}
	e = l.invoke(ctx, a.Repo, "", "start", a.Task, "--repo", a.Repo, "--kind", kind, flag, a.Initial, "--request", request)
	// A failed launcher can still have durably created the task.
	inst, _, readErr := l.inspect(a)
	if readErr == nil {
		return inst, nil
	}
	return "", errors.Join(e, readErr)
}
func (l localTasks) state(r channel.Route) (task.Spec, *task.State, error) {
	inst, s, e := l.inspect(r.Launch)
	if e != nil || inst != r.Instance {
		return s, nil, errOldPanel
	}
	var p published
	if paletteRead(l.directory(r.Launch), "state.json", &p) != nil || p.State == nil || p.Gate == nil {
		return s, nil, errOldPanel
	}
	return s, p.State, nil
}
func (l localTasks) Follow(ctx context.Context, r channel.Route, hash string) error {
	s, p, e := l.state(r)
	if e != nil {
		return e
	}
	if p.Stopped || r.Build {
		// External replies remain in the inbox. They cannot edit a live contract.
		return nil
	}
	if p.Study == nil {
		return errOldPanel
	}
	return l.invoke(ctx, r.Repo, pageVersion(r.Instance, s.Version(), p), "ctl", "study-input", r.Task, hash)
}
func (l localTasks) Inspect(ctx context.Context, r channel.Route) (channel.Observation, error) {
	_, s, e := l.state(r)
	o := channel.Observation{Instance: r.Instance, State: s}
	if e != nil {
		return o, e
	}
	if s.Stopped || !s.FinishedStudy() || s.Study.Paper == r.Last {
		return o, nil
	}
	// Reopen the evidence, frozen source and independent judgment before
	// returning a conclusion to a hub. State alone cannot certify a finding.
	link, b, e := flow.Link(ctx, l.home, r.Repo, r.Task, s.Study.Paper)
	if e != nil || link.Instance != r.Instance || link.Preliminary {
		return o, errOldPanel
	}
	o.Paper, o.Answer, o.Scene = link.Paper, b.Paper.Answer, b.Scene
	return o, nil
}

func listenerProjects(ctx context.Context, c channel.Rules) error {
	check := func(root string) error {
		g, e := project.Repository(ctx, root)
		if e != nil || g.Dir != root {
			return errors.New("渠道的项目路径需要指向实际的 Git 仓库根目录")
		}
		return nil
	}
	if c.Alerts != nil {
		if e := check(c.Alerts.Repo); e != nil {
			return e
		}
	}
	if c.Lark != nil {
		for _, rule := range c.Lark.Chats {
			if e := check(rule.Repo); e != nil {
				return e
			}
		}
	}
	for _, rule := range c.Issues {
		if e := check(rule.Repo); e != nil {
			return e
		}
	}
	return nil
}
func listen(args []string) error {
	if len(args) > 1 || len(args) == 1 && args[0] != "--check" && args[0] != "--status" && args[0] != "--start" {
		return errors.New("用法 fw listen [--check | --status | --start]")
	}
	task.Init("listen", "channels")
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer cancel()
	rules, e := channel.Load(task.Home)
	if e != nil {
		return e
	}
	// Keep one owner through feed changes, including the fallback to issues.
	if len(args) == 0 && os.Getenv("REX_BLOCK") != "" {
		lock, e := listenerLock("listener.lock", time.Now().Add(2*time.Second))
		if e != nil {
			return errors.New("已有接收进程或无法独占接收目录")
		}
		defer lock.Close()
	}
	if rules.Alerts == nil {
		return listenSources(ctx, args, rules)
	}
	p, err := sre.Status(task.Home)
	if err != nil {
		return err
	}
	if p.Enabled() {
		err = listenSources(ctx, args, rules)
		if !errors.Is(err, errAlertSwitch) || ctx.Err() != nil {
			return err
		}
	}
	// Do not re-enable alerts in this process, even after a quick off/on.
	// Release the previous listener lock before reconnecting the other feeds.
	rules = rules.WithoutAlerts()
	if len(rules.Issues) > 0 && rules.IssueStream == "" {
		fmt.Fprintln(os.Stderr, "告警已关。要继续单独接收 issue，请配置 issue_stream_when_off。")
		rules.Issues = nil
		if rules.Lark == nil {
			return errors.New("缺少独立的 issue 接收地址")
		}
	}
	if len(rules.Issues) == 0 && rules.Lark == nil {
		if len(args) == 1 && args[0] == "--status" {
			fmt.Println(`{"alerts":"off"}`)
			return nil
		}
		if len(args) == 1 && args[0] == "--start" {
			return sre.ErrDisabled
		}
		fmt.Println("飞轮排障和告警处理已关闭。没有其他启用的渠道。")
		return nil
	}
	fmt.Fprintln(os.Stderr, "告警已关闭，仅接收其他已启用的渠道。")
	return listenSources(ctx, args, rules)
}

func listenerLock(name string, end time.Time) (*os.File, error) {
	dir := filepath.Join(task.Home, "inbound")
	if e := os.MkdirAll(dir, 0700); e != nil {
		return nil, e
	}
	return proc.Lock(filepath.Join(dir, name), end)
}

// Serialize launchers until a listener takes its own lifetime lock.
// A successful Rex request alone does not establish ownership.
func startListener(ctx context.Context, open func(context.Context) error) error {
	starting, e := listenerLock("launch.lock", time.Time{})
	if e != nil {
		return errors.New("接收器正在启动或无法锁定接收目录")
	}
	defer starting.Close()
	probe := func() (bool, error) {
		f, e := listenerLock("listener.lock", time.Time{})
		if errors.Is(e, syscall.EWOULDBLOCK) {
			return true, nil
		}
		if e != nil {
			return false, e
		}
		return false, f.Close()
	}
	if busy, e := probe(); e != nil {
		return e
	} else if busy {
		return errors.New("已有接收进程。要改渠道，请先在原窗格按 Ctrl+C 停止接收")
	}
	if e := open(ctx); e != nil {
		return e
	}
	ctx, cancel := context.WithTimeout(ctx, task.RexWait())
	defer cancel()
	for {
		if busy, e := probe(); busy || e != nil {
			return e
		}
		select {
		case <-ctx.Done():
			return errors.New("未确认接收器启动，请检查 Rex 里的飞轮会话")
		case <-time.After(100 * time.Millisecond):
		}
	}
}

var errAlertSwitch = errors.New("告警开关已变更")

func listenSources(parent context.Context, args []string, rules channel.Rules) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	var e error
	hub := rules.Alerts != nil || len(rules.Issues) > 0
	var sources []string
	if hub {
		sources = append(sources, "hub")
	}
	if rules.Lark != nil {
		sources = append(sources, "lark")
	}
	if len(args) == 1 && args[0] == "--status" {
		all := map[string]channel.Status{}
		for _, name := range sources {
			s, e := channel.Open(task.Home, name)
			if e != nil {
				return e
			}
			st, e := s.Status()
			if e != nil {
				return e
			}
			all[name] = st
		}
		if len(all) == 1 && hub {
			fmt.Println(string(task.JSON(all["hub"])))
		} else {
			fmt.Println(string(task.JSON(all)))
		}
		return nil
	}
	if e = listenerProjects(ctx, rules); e != nil {
		return e
	}
	inspect := len(args) == 1 && args[0] == "--check"
	var sdk sre.Config
	var hubStream channel.Stream
	owner := channel.LocalOnCall()
	if rules.Alerts != nil {
		if e = owner.CheckOwner(); e != nil {
			return e
		}
		sdk, e = sre.Load(task.Home)
		if e != nil {
			return e
		}
		hubStream = sdk
		ver, e := sdk.Version(ctx)
		if e != nil {
			return e
		}
		if inspect {
			fmt.Printf("运维插件 %s %s，告警 %t，issue 仓库 %d。尚未连接。\n", ver.Version, ver.Build, rules.Alerts != nil, len(rules.Issues))
		}
	}
	if len(rules.Issues) > 0 {
		feed := channel.IssueStream{Home: task.Home, URL: rules.IssueStream}
		if rules.Alerts != nil {
			feed.Combined = &sdk
		}
		if e = feed.Check(); e != nil {
			return e
		}
		hubStream = feed
		if inspect && rules.Alerts == nil {
			fmt.Printf("issue 仓库 %d 个。只读接收，尚未连接。\n", len(rules.Issues))
		}
	}
	if rules.Lark != nil {
		if e = rules.Lark.Check(ctx); e != nil {
			return e
		}
		if inspect {
			fmt.Printf("飞书已核对应用和本地范围，共 %d 个会话，尚未接收或回复。\n", len(rules.Lark.Chats))
		}
	}
	if inspect {
		return nil
	}
	h := host.FromEnv()
	if h.Mode != "rex" || h.Server == "" {
		return errors.New("请指定 Rex 服务")
	}
	if len(args) == 1 || os.Getenv("REX_BLOCK") == "" {
		return startListener(ctx, h.Listener)
	}
	var wg sync.WaitGroup
	ends := make(chan error, len(sources))
	defer func() { cancel(); wg.Wait() }()
	var mu sync.Mutex
	last := map[string]time.Time{}
	for _, name := range sources {
		store, e := channel.Open(task.Home, name)
		if e != nil {
			return e
		}
		d := channel.Driver{Home: task.Home, Store: store, Rules: rules, Tasks: localTasks{task.Home}}
		var stream channel.Stream
		if name == "hub" {
			stream, d.GitHub = hubStream, ghissue.CLI
			if rules.Alerts != nil {
				d.Hub = channel.ExclusiveAlerts{Hub: sdk, Owner: owner}
			}
		} else {
			d.Lark = rules.Lark
		}
		wg.Go(func() {
			ends <- d.Run(ctx, stream, func(err error) {
				mu.Lock()
				defer mu.Unlock()
				if time.Since(last[name]) > 10*time.Second {
					fmt.Fprintln(os.Stderr, err)
					last[name] = time.Now()
				}
			})
		})
	}
	fmt.Println("飞轮 · 正在接收。按 Ctrl+C 停止接收，已开的任务保留。")
	if rules.Alerts == nil {
		return <-ends
	}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case e := <-ends:
			return e
		case <-tick.C:
			if err := sdk.Check(); err != nil {
				return errAlertSwitch
			}
		}
	}
}
