package proc

import (
	"fmt"
	"time"

	"github.com/ckanner/flywheel/internal/task"
)

// orphan.lock 只管首次认领和到期复核，不替代 run.lock，等交接时不持有。
type orphan struct {
	Boot             string
	Start            int64
	Parent, Child    Record
	RunGen, JudgeGen task.Generation
}

func (o orphan) same(r RunRecord, j Judge, boot string) bool {
	return o.Boot == boot && o.Parent == r.Record && o.Child == j.Record && o.RunGen.Matches(r.Gen) && o.JudgeGen.Matches(j.Gen) && r.Matches(j)
}

func (o orphan) left() time.Duration {
	return task.OrphanWait() - time.Duration(max(0, task.Awake()-o.Start))*time.Millisecond
}

// 只在确认上一任父子关系时开始计时。收到停止后独立的父进程即使没有投递者也要等到交接结束。
func checkOrphan(r RunRecord) (time.Duration, bool) {
	if r.JudgeGen == "" || r.Alive() {
		return 0, false
	}
	if _, ok := r.child(); !ok {
		return 0, false
	}
	defer MustLock(task.Dir+"orphan.lock", time.Now().Add(ExitWait)).Close()
	j, ok := r.child()
	if !ok || Registration() != r || r.Alive() {
		return 0, false
	}
	_, boot := task.Stamp()
	path := task.Dir + "orphan.json"
	var o orphan
	if !task.Read(path, &o) || !o.same(r, j, boot) {
		o = orphan{boot, task.Awake(), r.Record, j.Record, r.Gen, j.Gen}
		task.Save(path, o)
	}
	if left := o.left(); left > 0 {
		return left, true
	}

	// 在发信号前交给下一任记账。记账和信号之间自身被杀也保留可核的经过。
	task.Check(CheckOriginal())
	msg := fmt.Sprintf("孤儿裁判 %d 在%s，等了 %d 毫秒，已到回收期限", j.PID, j.Phase, task.Awake()-o.Start)
	pending := task.Dir + "reaped/" + string(j.Gen) + ".json"
	task.Save(pending, msg)
	current, ok := r.child()
	if !ok || !o.same(r, current, boot) || Registration() != r || r.Alive() {
		task.Remove(pending)
		return 0, false
	}
	task.Check(j.Kill(false, time.Now().Add(ExitWait)))
	return 0, true
}

func OrphanNotice() string {
	r := Registration()
	if r.Alive() {
		return ""
	}
	j, ok := r.child()
	if !ok {
		return ""
	}
	var o orphan
	_, boot := task.Stamp()
	if !task.Read(task.Dir+"orphan.json", &o) || !o.same(r, j, boot) {
		return ""
	}
	return fmt.Sprintf("在等上一任裁判 %d 收尾，最多还要 %d 毫秒", j.PID, max(0, o.left().Milliseconds()))
}
