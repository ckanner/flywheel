package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/flow"
	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/seat"
	"github.com/ckanner/flywheel/internal/task"
)

func manual(args []string) error {
	if len(args) < 2 {
		return errors.New("用法 fw prepare 或 approve 任务号")
	}
	op, id := args[0], args[1]
	task.Init("ctl", id)
	dir := filepath.Join(task.Home, "drafts", id)
	task.Mk(dir)
	lock, e := proc.Lock(filepath.Join(dir, "draft.lock"), time.Now().Add(3*time.Second))
	if e != nil {
		return e
	}
	defer lock.Close()
	if op == "start" {
		return startConversation(id, dir, args[2:])
	}
	flags := flag.NewFlagSet("fw "+op, flag.ContinueOnError)
	ctx := context.Background()
	if op == "prepare" {
		root := flags.String("repo", ".", "仓库")
		folder := flags.String("folder", "", "没有版本库的项目文件夹")
		path := flags.String("page", "", "手写约定文件")
		projectPath := flags.String("project", "", "确认过的项目配置")
		developer := flags.String("developer", "", "开发客户端")
		capture := flags.Bool("capture-hooks", false, "在隔离练习中保存原始钩子输入")
		if e = flags.Parse(args[2:]); e != nil {
			return e
		}
		if flags.NArg() != 0 || *path == "" {
			return errors.New("用法 fw prepare 任务号 --repo 仓库 --page 约定 --project 项目配置")
		}
		if e = selectRoot(ctx, flags, root, *folder); e != nil {
			return e
		}
		if *projectPath == "" {
			*projectPath, e = flow.DefaultConfig(ctx, task.Home, *root)
			if e != nil {
				return e
			}
		}
		raw, e := task.ReadFile(*path, 1<<20)
		if e != nil {
			return e
		}
		p, e := agreement.Parse(string(raw))
		if e != nil {
			return e
		}
		cfg, e := seat.LoadConfig(task.Home)
		if e != nil {
			return e
		}
		dev, review, e := cfg.Pair(p.Difficulty, *developer)
		if e != nil {
			return e
		}
		dev.CaptureHooks = *capture
		v, e := (flow.Prepare{Home: task.Home, User: os.Getenv("HOME"), ID: id, Root: *root, ProjectPath: *projectPath, Raw: p.Raw, Developer: dev, Reviewer: review}).Prepare(ctx)
		if e != nil {
			return e
		}
		task.Save(dir+"/current.json", v.Revision)
		fmt.Println(string(task.JSON(v)))
		return nil
	}
	rev := flags.String("revision", "", "本次待批准编号")
	choices := map[string]string{}
	for flagName, value := range map[string]string{"fix": evidence.Fix, "leave": evidence.Leave} {
		flags.Func(flagName, "基线处置的检查编号", func(id string) error {
			if strings.TrimSpace(id) == "" || choices[id] != "" {
				return errors.New("每条基线问题只选一次")
			}
			choices[id] = value
			return nil
		})
	}
	if e = flags.Parse(args[2:]); e != nil {
		return e
	}
	if flags.NArg() != 0 || *rev == "" {
		return errors.New("用法 fw approve 任务号 --revision 编号 [--fix A1] [--leave A0]")
	}
	var latest string
	if e := task.ReadJSON(dir+"/current.json", &latest); e != nil {
		return e
	}
	if *rev != latest {
		return errors.New("送审版本已经改变，请先查看新版")
	}
	o, e := flow.Proposed(task.Home, id, *rev)
	if e != nil {
		return e
	}
	if _, e = os.Lstat(filepath.Clean(task.Dir)); !os.IsNotExist(e) {
		return errors.New("任务已存在")
	}
	host.FromEnv().CheckVersion()
	if e = checkClients(o.Developer, o.Reviewer); e != nil {
		return e
	}
	spec, e := (flow.Proposal{Order: o, Revision: *rev}).Approve(ctx, task.Home, choices)
	if e != nil {
		return e
	}
	file := filepath.Join(dir, spec.Order+".spec.json")
	task.Save(file, spec)
	open(file)
	fmt.Printf("已批准 %s 的约定，版本 %s\n", id, spec.Order)
	return nil
}
