package main

import (
	"context"
	"errors"
	"github.com/ckanner/flywheel/internal/flow"
	"github.com/ckanner/flywheel/internal/host"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/ckanner/flywheel/internal/kind"
	"github.com/ckanner/flywheel/internal/seat"
	"github.com/ckanner/flywheel/internal/task"
	"github.com/ckanner/flywheel/internal/terminal"
)

func picker(menu kind.Menu, cfg seat.Config) []pick {
	var v []pick
	if cfg.CanDecide() && len(menu) > 1 {
		v = append(v, pick{"decide", "让它自己判断"})
	}
	for _, o := range menu {
		v = append(v, pick{o.ID, o.Name})
	}
	if _, ok := menu.Find("build"); ok {
		v = append(v, pick{"auto", "做出来，别停"})
	}
	return v
}
func chooseKind(id, dir, request string, ask bool) (string, error) {
	if strings.TrimSpace(request) == "" || len(request) > 64<<10 || !utf8.ValidString(request) || strings.ContainsRune(request, 0) {
		return "", errors.New("请写一句要做的事，最长 64 KiB")
	}
	menu, e := kind.Available()
	if e != nil {
		return "", e
	}
	if len(menu) == 1 {
		return menu[0].ID, nil
	}
	c, e := seat.LoadConfig(task.Home)
	if e != nil {
		return "", e
	}
	if ask && !c.CanDecide() {
		return "", errors.New("未开启自动判断")
	}
	if _, e = os.Stat(task.Dir + "spec.json"); !os.IsNotExist(e) {
		return "", errors.New("任务编号已在使用")
	}
	signals, stop := signal.NotifyContext(context.Background(), syscall.SIGHUP, syscall.SIGTERM, os.Interrupt)
	defer stop()
	ctx, cancel := context.WithCancel(signals)
	defer cancel()
	race := kind.New(menu, cancel)
	join := make(chan struct{})
	if ask {
		go func() {
			defer close(join)
			begin := time.Now()
			reply, e := c.Decide(ctx, task.Home, os.Getenv("HOME"), menu.Prompt(request))
			race.Reply(ctx, reply.Body, e, time.Since(begin))
		}()
	} else {
		race.Manual()
		close(join)
	}
	e = terminal.Run(ctx, race.Source(id, request))
	cancel()
	<-join
	choice := race.Get()
	task.Save(filepath.Join(dir, "selection-"+task.Token()+".json"), choice)
	if e != nil {
		return "", e
	}
	if signals.Err() != nil || choice.Pick == "" {
		return "", errors.New("已取消选择")
	}
	return choice.Pick, nil
}

// A category change starts a separate history and never transports a grant.
// The old task stays paused, including if the operator closes the new picker.
func (d *dashboard) replaceKind(ctx context.Context, p published, version string) (string, error) {
	c := d.spec
	c.Activate(p.CurrentBuild)
	var request string
	if c.Inquiry != nil {
		request = c.Inquiry.Request
	} else if p.Planning() && p.Plan.Phase != task.PlanInstalling {
		b, e := flow.LoadBrief(task.Home, task.ID, c)
		if e != nil {
			return "", e
		}
		if b.Previous == "" {
			request = b.Request
		}
	}
	if request == "" || c.Order != "" || p.Stopped || p.Finished() || p.Gate.Paused {
		return "", errOldPanel
	}
	cmd := exec.CommandContext(ctx, task.Self, "ctl", "pause", task.ID)
	cmd.Env = append(os.Environ(), panelEnv+"="+version)
	cmd.WaitDelay = time.Second
	if b, e := cmd.CombinedOutput(); e != nil {
		if len(b) > 0 {
			return "", errors.New(strings.TrimSpace(string(b)))
		}
		return "", e
	}
	next := "F" + strings.SplitN(task.Token(), "-", 2)[1]
	task.Save(filepath.Join(task.Home, "drafts", task.ID, "switch-"+next+".json"), map[string]string{"version": version, "next": next})
	if e := host.Load().Picker(ctx, c.Main, "start", next, "--repo", c.Main, "--kind", "choose", "--request", request); e != nil {
		return "", e
	}
	return "原任务已暂停，新编号 " + next + " 重新选择", nil
}
