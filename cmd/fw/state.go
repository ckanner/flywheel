package main

import (
	"fmt"
	"os"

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
	task.Must(task.ReadJSON(task.Dir+"spec.json", &task.Config))
	return replay(false).State, nil
}

func liveJudge() bool {
	var run proc.RunRecord
	var j proc.Judge
	if !task.Read(task.Dir+"run.json", &run) || !task.Read(task.Dir+"judge.json", &j) {
		return false
	}
	return run.Attempt != "" && run.Attempt == j.Attempt && j.Reason == "" && j.Recovered != 0 &&
		j.Parent.PID == run.PID && j.Parent.Born == run.Born && run.Alive() && j.Alive()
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
	if err := task.ReadJSON(task.Dir+"state.json", &result.published); err != nil {
		result.Snapshot = true
		if !active {
			if restored, why := rebuild(); why == nil {
				result.State = restored
				result.Warning = restored.JobWarning
				if !os.IsNotExist(err) {
					result.Warning = err.Error()
				}
			} else {
				result.Problem = fmt.Sprintf("%v，%v", err, why)
				result.Line, result.Needs = "无法重建现状", true
			}
		}
	}
	if active {
		result.Snapshot = true
		result.Line, result.Needs = f.String(), f.Held
	} else if fault != nil && !os.IsNotExist(fault) {
		result.Snapshot = true
		result.Line, result.Needs = fault.Error(), true
	} else if err := task.Try(func() { result.Snapshot = result.Snapshot || !liveJudge() }); err != nil {
		result.Snapshot, result.Needs, result.Problem = true, true, err.Error()
	}
	fmt.Println(string(task.JSON(result)))
}
