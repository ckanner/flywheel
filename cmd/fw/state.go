package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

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
	active := fault == nil && f.Recovered == 0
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
			result.State = restored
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
	switch {
	case result.StopComplete:
		result.Line, result.Needs, result.Snapshot = "已停止", false, true
		if issue == nil {
			result.PaneWarning = host.PaneWarning()
		}
	case task.ReadJSON(task.Dir+"run.json", &run) == nil && run.StopFailed.At != 0:
		result.Line, result.Needs = proc.StopFailure(run.StopFailed.Phase, run.StopFailed.Reason), true
	case active:
		result.Line, result.Needs = f.String(), f.Held
	case fault != nil && !os.IsNotExist(fault):
		result.Snapshot = true
		result.Line, result.Needs = fault.Error(), true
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
	if !result.Snapshot {
		err := task.Try(func() {
			present, warning := proc.Registration().Presence()
			if warning != "" {
				result.Warning = strings.TrimSpace(result.Warning + "\n" + warning)
			} else {
				result.Snapshot = !present
			}
		})
		if err != nil {
			result.Snapshot, result.Needs = true, true
			result.Problem = strings.TrimSpace(result.Problem + "\n" + err.Error())
		}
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
	result.MailProof = nil
	_, err = fmt.Println(string(task.JSON(result)))
	task.Must(err)
}
