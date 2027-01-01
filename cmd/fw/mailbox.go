package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 搬到别处的同号任务只能用来提示，不能代替原位置的登记。
func elsewhere(m proc.MailEvidence) string {
	base := task.Home + "/tasks/"
	entries, _ := os.ReadDir(base)
	for _, f := range entries {
		path := base + f.Name()
		if !f.IsDir() || path == m.Path {
			continue
		}
		var id string
		var h struct{ Instance string }
		if task.ReadJSON(path+"/mailbox.json", &id) != nil && task.ReadJSON(path+"/host.json", &h) == nil {
			id = h.Instance
		}
		if id == m.ID {
			return "另在 " + path + " 找到同号任务。"
		}
	}
	return ""
}

func mailDisplay(s *task.State, old string) string {
	if old == "" || old != s.Mailbox && old != s.ReleaseWarning {
		return old
	}
	var t mailTrouble
	task.Check(json.Unmarshal(s.MailProof, &t))
	return mailReason(t.MailEvidence, t.Kind)
}

func mailProblem(m proc.MailEvidence, v string) bool {
	return v == "停" && (m.Box == "本号" || m.Box == "读不出" || m.Unnamed()) ||
		slices.Contains([]string{"占", "拒", "先找", "等", "活", "疑", "失", "停留", "重看", "搬停", "副"}, v)
}

func mailReason(m proc.MailEvidence, v string) string {
	switch v {
	case "副":
		return m.CopyError().Error()
	case "归":
		return "信箱已经归 " + filepath.Base(m.Path) + "（" + m.Path + "），不用再放开。"
	}
	if !mailProblem(m, v) {
		return ""
	}
	if m.Me == "查不清" {
		return m.Issue
	}
	cmd := func(op string) string { return task.Ctl(op, task.ID, task.Home) + "。" }
	over := m.Op == "stop" || m.Me == "停完"
	away := m.Box == "本号" && m.Place == "异处"
	if v == "拒" && (m.Me == "合并" || m.Me == "在干" && m.Box == "本号" && !away) {
		if m.Op == "resume" {
			return "任务已合并"
		}
		why := "信箱要等这件事停止后才能放开。"
		if away && !m.CanTouch() {
			why = m.Path + "：" + m.Issue + "。请先恢复原位置。"
		}
		return why + "请执行 " + cmd("stop")
	}
	why := m.Issue
	if why != "" && !strings.HasSuffix(why, "。") {
		why += "。"
	}
	if m.Box == "别号" || away {
		where := map[string]string{
			"在": "那一件还在。", "合并": "那一件已合并，还没停。", "停完": "那一件已停止，信箱还没放开。",
			"没了": "登记的目录已经没有了。", "空了": "目录里的两份编号文件都没有了。",
		}
		why = fmt.Sprintf("信箱登记给 %s（编号 %s，目录 %s）。%s%s", filepath.Base(m.Path), m.ID, m.Path, where[m.There], why)
	}
	next := "请执行 " + cmd("resume")
	if over {
		next = "处理好以后执行 " + cmd("release")
		why = "任务已停止，信箱没放开。" + task.Mail("mailbox.json") + "：" + why
		if m.Unnamed() {
			return why + "这一件已经停了，用不着信箱，可以不管。下一件要用这棵树的任务会停在这里，到时在那一件里确认、放开。"
		}
	} else if away {
		next = "请执行 " + cmd("find")
	} else if m.Failed && m.Op == "release" {
		next = "请执行 " + cmd("release") + "再执行 " + cmd("resume")
	}
	switch {
	case m.Home == "查不清":
		why += "请先恢复原位置或任务的 host.json。"
	case !over && m.Me == "编号坏了":
		why += "请先恢复任务编号文件。"
	case !over && m.Moved:
		why += "请先恢复 spec.json。"
	}
	switch {
	case m.Box == "读不出" || m.Failed && m.Retry:
		return why + "请先修复权限或磁盘问题。" + next
	case m.Failed:
		return why + "请先改好上述文件。" + next
	case v == "等":
		return why + next
	case m.Unnamed() || m.CanTouch():
		switch {
		case m.Unnamed():
			why = task.Mail("mailbox.json") + "：" + why
		case m.Box == "别号":
			why += "请先确认原任务不再使用这个信箱。"
		case away:
			why = "任务已搬家。" + why
		case m.Box == "空的" || m.Box == "没有信箱":
			why += task.Mail("mailbox.json") + " 缺少登记。"
		}
		why += m.ClientIssue
		if m.Unnamed() {
			why += "请先确认没有哪一件还在用这个信箱。"
		}
		if m.ClientIO {
			why += "请先修复权限或磁盘问题。"
		}
		live := m.Live || m.Client == "活着"
		if live && m.Unnamed() {
			why += "它还开着，等它退了以后再按。"
		} else if live && (m.Client != "活着" || m.Box != "本号" || m.Stray || away || over) {
			why += "请关掉旧客户端。"
		}
		if len(m.Broken) > 0 {
			why += "请核实客户端已退出，把 " + strings.Join(m.Broken, "、") + " 挪到 " + task.Work("") + " 下另起一个名字。"
		}
		if !m.Unnamed() && m.Box != "别号" {
			return why + next
		}
	case !over && m.There == "在":
		return why + "它在用，请在这里等它停下以后执行 " + cmd("resume")
	case !over && m.There == "合并":
		return why + "请执行 " + task.Ctl("stop", filepath.Base(m.Path), filepath.Dir(filepath.Dir(m.Path))) + "。停不掉时，把该任务目录整个挪走。再执行 " + cmd("resume")
	default:
		return why + "请先恢复原位置，确认任务已经没了就移走坏链接或那个目录。" + next
	}
	return why + "请执行 " + cmd("release") + "再执行 " + cmd("resume")
}

func claimMail(v string) error {
	ignore := task.Work(".gitignore")
	if _, err := os.Lstat(ignore); os.IsNotExist(err) {
		tmp := ignore + "." + task.Token()
		task.Put(tmp, []byte("*\n"), 0600)
		defer os.Remove(tmp)
		task.Point("link")
		if err := os.Link(tmp, ignore); err != nil && !os.IsExist(err) {
			return err
		}
	}
	if b, err := task.ReadFile(ignore, 1<<20); err != nil {
		return err
	} else if string(b) != "*\n" {
		return fmt.Errorf("%s 内容不符，应为单独一行 *", ignore)
	}
	if v != "用" && v != "同" {
		task.Save(task.Mail("mailbox.json"), task.MailID()+" "+filepath.Clean(task.Dir))
	}
	return nil
}

func mailAction(op string, end time.Time, state *task.State, use func()) (string, string) {
	v, m := tryMail(op, end, state, use)
	return v, mailReason(m, v)
}

// 人按的命令只等锁。自动接手和复核时，读写失败还不能说明信箱已经换了主人。
func handleMail(op string, end time.Time, state *task.State, use func()) (string, proc.MailEvidence) {
	m, lock, err := proc.LockMail(op, end, state)
	if lock != nil {
		defer lock.Close()
	}
	v := m.Verdict()
	if err == nil {
		switch v {
		case "认", "用", "同", "搬", "搬停":
			if use != nil {
				use()
			} else if op == "复核" {
				err = proc.Protect(func() { task.Check(hook.Flush(state)) })
			} else {
				err = proc.Protect(func() { task.Check(claimMail(v)) })
			}
		case "放", "停放":
			err = renameExclusive(filepath.Clean(task.Mail("")), task.Work("released-"+task.Token()))
		}
	}
	// 锁忙不能盖掉编号或工作树的核对结果，读不出时仍要重看。
	if err != nil && (!m.Busy || v == "等" || v == "停留") {
		m.Issue, m.Retry = err.Error(), proc.MailIO(err)
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return "等", m
		}
		m.Failed, v = true, "疑"
	}
	if m.Retry && (op == "open" || op == "起来" || op == "复核") && (v == "疑" || v == "拒" || v == "先找") {
		v = "重看"
	}
	return v, m
}

func releaseMail(op string, end time.Time) (string, string) {
	return mailAction(op, end, nil, nil)
}

// 只有放开要在这里等锁，其他操作由裁判下一眼重试。
func tryMail(op string, end time.Time, state *task.State, use func()) (string, proc.MailEvidence) {
	if end.IsZero() {
		end = time.Now().Add(2 * readLimit * time.Second)
	}
	for n := 1; ; n++ {
		start := time.Now()
		v, m := handleMail(op, end, state, use)
		if v != "等" || op != "stop" && op != "release" || n >= readLimit || time.Until(end) <= time.Second {
			return v, m
		}
		// 等忙锁本身已花去的一秒也算在两次尝试的间隔内。
		pause := time.Second
		if m.Busy && op == "stop" {
			pause -= time.Since(start)
		}
		select {
		case <-task.ParentGone():
			return v, m
		case <-time.After(pause):
		}
	}
}

func (j *runner) bindMailbox() {
	op := "起来"
	if j.Seq == 0 {
		op = "open"
	}
	j.mail(op, nil)
}

const mailSource = "信箱归属"

type mailTrouble struct {
	proc.MailEvidence
	Kind string
}

func (t mailTrouble) Error() string {
	return strings.TrimSpace(task.Mail("mailbox.json") + "：" + t.Path + " " + t.Issue + t.ClientIssue)
}

func (t mailTrouble) facts() facts {
	if !mailProblem(t.MailEvidence, t.Kind) {
		return facts{}
	}
	return facts{Mail: &t}
}

// 一批观察里收件、发布、轮询都可能碰到信箱。失败后至少隔一秒才再试。
func (j *runner) mail(op string, use func()) string {
	if time.Since(j.issues[mailSource].since) < time.Second {
		return "等"
	}
	j.mailOp = op
	v, m := handleMail(op, time.Now().Add(time.Second), j.State, use)
	if task.Orphaned() {
		return "等"
	}
	if v == "失" {
		m.Issue += elsewhere(m)
	}
	t := mailTrouble{m, v}
	if v == "等" || v == "重看" {
		j.result(mailSource, t)
		if j.issues[mailSource].count != 0 || j.lockTimeout != "" {
			return "等"
		}
		return "疑"
	}
	delete(j.issues, mailSource)
	d := t.facts()
	if d.Mail != nil || j.Mailbox != "" {
		j.record("mailbox", d)
		if d.Mail != nil {
			j.cancel()
		}
	}
	return v
}

func (j *runner) withMail(use func()) {
	if j.Gate.Done || j.Stopped {
		return
	}
	if j.mailOp == "" {
		j.bindMailbox()
	}
	if j.Mailbox != "" {
		task.Check(context.Canceled)
	}
	if v := j.mail("复核", use); v != "用" && v != "同" {
		task.Check(context.Canceled)
	}
}
