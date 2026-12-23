package main

import (
	"fmt"
	"os"
	"strings"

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
		Snapshot bool          `json:"snapshot"`
		Failure  *proc.Failure `json:"failure,omitempty"`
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
		if !active {
			if restored, why := rebuild(); why == nil {
				result.State = restored
				result.Warning = restored.JobWarning
			} else {
				result.Problem = fmt.Sprintf("%v，%v", err, why)
				result.Line, result.Needs = "无法重建现状", true
			}
		}
		if !os.IsNotExist(err) {
			result.Warning = strings.TrimSpace(result.Warning + "\n" + err.Error())
		}
	}
	if active {
		result.Line, result.Needs = f.String(), f.Held
	} else if fault != nil && !os.IsNotExist(fault) {
		result.Snapshot = true
		result.Line, result.Needs = fault.Error(), true
	}
	// 复制品允许看快照，但不能拿拷来的父子登记去投询问。
	if !task.Current() || proc.CheckOriginal() != nil {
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
	if result.StopComplete && result.ReleaseWarning != "" {
		switch proc.InspectMail("release", result.State).Verdict() {
		case "空", "归":
			result.ReleaseWarning = ""
		default:
			result.ReleaseWarning = mailAdvice(result.ReleaseWarning, "release")
		}
	}
	_, err = fmt.Println(string(task.JSON(result)))
	task.Must(err)
}
