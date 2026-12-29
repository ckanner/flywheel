package main

import (
	"os"
	"slices"
	"testing"

	"github.com/ckanner/flywheel/internal/task"
)

func TestUnreadChangesOnAnIdleDeliveryPage(t *testing.T) {
	j := t3Page(t)
	v5Looks(j, 3)
	seq := j.Seq
	page := j.Gate.Wait.ID
	check := func(want ...string) {
		t.Helper()
		v5Looks(j, 3)
		var disk task.State
		if !task.Read(task.Dir+"state.json", &disk) || disk.Gate == nil || disk.Gate.Wait == nil || disk.Gate.Wait.ID != page || disk.Gate.Wait.Kind != "deliver" || !slices.Equal(disk.Unread, want) || !slices.Equal(j.Unread, want) || disk.Gate.Paused || j.Seq != seq {
			t.Errorf("等交付时文件变化，未读应为 %v，内存 %v、现状 %v、原序号 %v、现 %v，停着 %v", want, j.Unread, disk.Unread, seq, j.Seq, j.Held)
		}
	}
	check()
	q, d := "question.json", "dispute.json"
	task.Put(task.Mail(q), []byte("{"), 0o600)
	check(q)
	// 短时读不明，不能把上一眼的提示擦掉，也不能确认旧页。
	task.Must(os.Remove(task.Mail(q)))
	task.Must(os.Symlink(q, task.Mail(q)))
	if _, err := j.readUnread(); err == nil || !slices.Equal(j.computeUnread(), []string{q}) {
		t.Fatal("读失败不能当成文件被撤回")
	}
	task.Must(os.Remove(task.Mail(q)))
	task.Put(task.Mail(q), []byte("{"), 0o600)
	task.Put(task.Mail(d), []byte("{"), 0o600)
	check(q, d)
	task.Must(os.Remove(task.Mail(q)))
	check(d)
	task.Must(os.Remove(task.Mail(d)))
	check()
}

func TestDeliveryRejectsAViewBeforeTheNextPoll(t *testing.T) {
	// BindInstance exports the identity for child processes. Restore it when this lab ends.
	t.Setenv("FW_TASK_ROOT", "")
	j := t3Page(t)
	v5Looks(j, 3)
	task.Config.Order = "approved"
	task.Save(task.Dir+"spec.json", task.Config)
	task.BindInstance("open", "")
	rev := pageVersion(task.Instance(), task.Config.Version(), j.State)
	if rev == "" {
		t.Fatal("缺少面板版本")
	}
	id := j.Gate.Wait.ID
	if !j.matchesView(task.Message{Op: "rework", View: rev}) {
		t.Fatal("初始页就已过期")
	}
	task.Put(task.Mail("question.json"), []byte("{"), 0o600)
	m := task.Message{Op: "rework", Args: []string{task.Num(id), "不该受理"}, View: rev}
	for _, op := range []string{"merge", "rework", "ack"} {
		if j.matchesView(task.Message{Op: op, View: rev}) {
			t.Fatalf("%s 还认旧页", op)
		}
	}
	reason, done := j.decide("before-refresh", m)
	if !done || reason != "这一版已经变了" || j.Gate.Wait == nil || j.Gate.Wait.ID != id || !slices.Equal(j.Unread, []string{"question.json"}) {
		t.Fatalf("下一次轮询前的旧页不能返工：完成=%v，回复=%q，未读=%v，等待=%+v", done, reason, j.Unread, j.Gate.Wait)
	}
}
