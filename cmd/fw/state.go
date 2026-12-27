package main

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 重放也可能正是裁判起不来的原因，不能让它遮住父进程留下的诊断。
func rebuild() (s *task.State, err error) {
	defer func() {
		if e := recover(); e != nil {
			err = fmt.Errorf("重放 events.jsonl：%v", e)
		}
	}()
	task.LoadSpec()
	return replay(false).State, nil
}

func printState() {
	var result struct {
		published
		PaneWarning string        `json:",omitempty"`
		Snapshot    bool          `json:"snapshot"`
		Failure     *proc.Failure `json:"failure,omitempty"`
	}
	result.State = &task.State{}
	var f proc.Failure
	fault := task.ReadJSON(task.Dir+"failure.json", &f)
	if fault == nil {
		result.Failure = &f
	}
	active := fault == nil && f.At != 0 && f.Recovered == 0
	path := task.Dir + "state.json"
	err := task.ReadJSON(path, &result.published)
	if err == nil && result.Gate == nil {
		err = fmt.Errorf("%s：缺少裁判状态", path)
	}
	if err != nil {
		// 解码失败前可能已填了一部分字段，不能混进快照。
		result.published = published{State: &task.State{}}
		result.Snapshot = true
		if restored, why := rebuild(); why == nil {
			result.State = visibleState(restored)
			result.Warning = restored.JobWarning
		} else if !active {
			result.Problem = fmt.Sprintf("%v，%v", err, why)
			result.Line, result.Needs = "无法重建现状", true
		}
		if !os.IsNotExist(err) {
			result.Warning = strings.TrimSpace(result.Warning + "\n" + err.Error())
		}
	}
	// 复制品只看快照，不能用拷来的父子登记投询问，也不提示关格、放开信箱。
	issue := proc.CheckOriginal()
	var run proc.RunRecord
	runErr := task.ReadJSON(task.Dir+"run.json", &run)
	var pendingStop, abandoned bool
	if !result.StopComplete && (os.IsNotExist(runErr) || runErr == nil && !run.Alive()) {
		if result.Stopped || runErr == nil && run.StopFailed.At != 0 {
			abandoned = true
		} else if files, err := task.List("in"); err == nil {
			for _, p := range task.PendingStops(files) {
				pendingStop = true
				if info, err := task.Lstat(p); err == nil && time.Since(info.ModTime()) >= 2*time.Second {
					abandoned = true
				}
			}
		}
	}
	switch {
	case result.StopComplete:
		result.Line, result.Needs, result.Snapshot = "已停止", false, true
		if issue == nil {
			result.PaneWarning = host.PaneWarning()
			task.Config.Keep = task.OptionalSpec().Keep
			if left := leftovers(result.State, result.Warning, true); left != "" {
				result.Warning = strings.TrimSpace(result.Warning + "\n" + left)
			}
			if copies := leftoverCopies(); copies != "" {
				result.Warning = strings.TrimSpace(result.Warning + "\n" + copies)
			}
		}
	case runErr != nil && !os.IsNotExist(runErr):
		result.Line, result.Needs, result.Snapshot = proc.UnreadableStop(runErr), true, true
	case abandoned:
		line := "停止没办完，现在没有进程在办，请执行 " + task.Ctl("stop", task.ID, task.Home)
		if runErr == nil && run.StopFailed.At != 0 {
			line = proc.StopFailure(run.StopFailed.Phase, run.StopFailed.Reason) + "；" + line
		}
		result.Line, result.Needs, result.Snapshot = line, true, true
	default:
		bestAt := int64(-1)
		pick := func(at int64, line string, needs bool) {
			if at > bestAt {
				bestAt, result.Line, result.Needs = at, line, needs
			}
		}
		if runErr == nil && run.StopFailed.At != 0 {
			pick(run.StopFailed.At, proc.StopFailure(run.StopFailed.Phase, run.StopFailed.Reason), true)
		}
		if runErr == nil && run.Held.At != 0 {
			pick(run.Held.At, run.Held.Reason, true)
		}
		if active {
			pick(f.At, f.String(), f.Held)
		}
		if bestAt < 0 && fault != nil && !os.IsNotExist(fault) {
			result.Snapshot, result.Line, result.Needs = true, fault.Error(), true
		} else if bestAt < 0 && err != nil && !os.IsNotExist(err) {
			result.Line, result.Needs = proc.UnreadableStop(err), true
		}
	}
	if issue != nil {
		result.Snapshot, result.ReleaseWarning = true, ""
		if errors.Is(issue, proc.ErrCopy) {
			result.Line, result.Needs = issue.Error(), false
		} else {
			result.Warning = strings.TrimSpace(issue.Error() + "\n" + result.Warning)
		}
	} else if !task.Current() {
		result.Snapshot = true
	}
	ask := issue == nil && !result.StopComplete && !abandoned && task.Current()
	if ask && runErr != nil {
		ask = false
		result.Snapshot = true
	}
	if ask {
		err := task.Try(func() {
			r := proc.Registration()
			a := r.Ask()
			switch {
			case a.RunGen != "" && a.Held:
				result.Line, result.Needs, result.Snapshot = a.Phase, true, true
			case a.JudgeGen != "":
				result.Snapshot = result.Snapshot || a.Phase == proc.Closing
			default:
				if r.HasChild() && r.Alive() && proc.Registration() == r {
					result.Warning = strings.TrimSpace(result.Warning + "\n尚未确认裁判是否在场：" + a.Phase)
				} else {
					result.Snapshot = true
				}
			}
		})
		if err != nil {
			result.Snapshot, result.Needs = true, true
			result.Problem = strings.TrimSpace(result.Problem + "\n" + err.Error())
		}
	}
	if fault != nil && !os.IsNotExist(fault) && result.Line != fault.Error() {
		result.Warning = strings.TrimSpace(result.Warning + "\n" + fault.Error())
	}
	hasReason := active || (runErr == nil && (run.StopFailed.At != 0 || run.Held.At != 0)) ||
		(fault != nil && !os.IsNotExist(fault)) || (runErr != nil && !os.IsNotExist(runErr))
	if result.Snapshot && !hasReason && !result.Needs && (result.Gate == nil || !result.Gate.Done) && !result.Stopped && !pendingStop && issue == nil &&
		(runErr != nil || !run.Alive()) {
		note := "父进程不在了，没有留下原因。请执行 " + task.Ctl("find", task.ID, task.Home)
		result.Warning = strings.TrimSpace(result.Warning + "\n" + note)
		result.Needs = true
	}
	if issue := task.CheckInstance(false); issue != nil {
		result.Warning = strings.TrimSpace(result.Warning + "\n" + issue.Error())
	}
	if result.Mailbox != "" && issue == nil {
		result.Line, result.Mailbox = mailDisplay(result.State, result.Line), mailDisplay(result.State, result.Mailbox)
	}
	if result.StopComplete && result.ReleaseWarning != "" {
		switch proc.InspectMail("release", result.State).Verdict() {
		case "空", "归":
			result.ReleaseWarning = ""
		default:
			result.ReleaseWarning = mailDisplay(result.State, result.ReleaseWarning)
		}
	}
	if issue == nil && !result.Stopped && !pendingStop && !abandoned && task.Current() {
		// 没有撤销期时挂断可能先于轮询。只给这一份现状补上已核实的暂停，不代裁判写流水。
		if runErr == nil && !run.StopOnly && !run.Alive() && !slices.Contains(result.Held, "run") && run.Block != "" {
			_ = task.Try(func() {
				if host.Load().MissingRun(run.Block) && proc.Registration() == run && !run.Alive() {
					result.Snapshot = true
					result.Held = append(result.Held, "run")
					if result.Gate != nil {
						result.Gate.Paused = true
					}
				}
			})
		}
		var actions []string
		for _, role := range result.Held {
			switch role {
			case "run":
				actions = append(actions, task.Ctl("find", task.ID, task.Home))
			case "plan", "dev":
				actions = append(actions, task.Ctl("reopen", task.ID, task.Home, role))
			}
		}
		for _, action := range actions {
			result.Needs = true
			if !strings.Contains(result.Warning, action) && !strings.Contains(result.Line, action) {
				result.Warning = strings.TrimSpace(result.Warning + "\n窗格已关，请执行 " + action)
			}
		}
	}
	result.MailProof = nil
	var size oversizeNotice
	if e := task.ReadJSON(task.Dir+"oversize.json", &size); e == nil && size.Seq > result.Seq {
		result.Needs, result.Snapshot = true, true
		result.Warning = strings.TrimSpace(result.Warning + "\n" + size.Reason)
	} else if e != nil && !os.IsNotExist(e) {
		result.Warning = strings.TrimSpace(result.Warning + "\n" + e.Error())
	}
	_, err = fmt.Println(string(task.JSON(result)))
	task.Must(err)
}
