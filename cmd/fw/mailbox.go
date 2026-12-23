package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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

// 流水只存原因和下一步。搬家后再显示时，自己这件事用现在的数据目录。
func mailAdvice(why, next string) string {
	lead := "请执行 "
	switch {
	case next == "等停":
		lead, next = "请在这里等它停下以后执行 ", "resume"
	case next == "release":
		lead = "处理好以后执行 "
	case filepath.IsAbs(next):
		why += "请执行 " + task.Ctl("stop", filepath.Base(next), filepath.Dir(filepath.Dir(next))) + "。停不掉时，把该任务目录整个挪走。"
		next = "release resume"
	}
	for _, op := range strings.Fields(next) {
		why += lead + task.Ctl(op, task.ID, task.Home) + "。"
		lead = "再执行 "
	}
	return why
}

func mailReason(m proc.MailEvidence, v string) string {
	return mailAdvice(mailText(m, v))
}

func mailText(m proc.MailEvidence, v string) (string, string) {
	switch v {
	case "副":
		return "这是复制品，原件在 " + m.Path + "。" + m.Issue, ""
	case "归":
		return "信箱已经归 " + filepath.Base(m.Path) + "（" + m.Path + "），不用再放开。", ""
	case "停":
		if m.Box == "没有信箱" || m.Box == "空的" || m.Occupied() || m.Box == "别号" && m.Client != "查不清" {
			return "", ""
		}
	case "占", "拒", "先找", "等", "活", "疑", "失", "停留", "重看", "搬停":
	default:
		return "", ""
	}
	why := ""
	if m.Issue != "" {
		why = strings.TrimSuffix(m.Issue, "。") + "。"
	}
	switch {
	case m.Home == "查不清":
		why += "请恢复原位置或任务的 host.json。"
	case m.Me == "合并" && m.Op == "resume":
		return "任务已合并", ""
	case m.Me == "编号坏了" && m.Op != "stop":
		why += "请恢复任务编号文件。"
	case m.Moved && m.Me == "在干" && m.Op != "stop":
		why += "请恢复 spec.json。"
	}
	if m.Box == "读不出" || m.ClientIO || m.Busy && m.Retry {
		why += "请先修复权限或磁盘问题。"
	}
	if m.Box == "别号" || m.Box == "本号" && m.Place == "异处" {
		where := map[string]string{
			"在": "那一件还在。", "合并": "那一件已合并，还没停。", "停完": "那一件已停止，信箱还没放开。",
			"没了": "登记的目录已经没有了。", "空了": "目录里的两份编号文件都没有了。",
		}
		why = fmt.Sprintf("信箱登记给 %s（编号 %s，目录 %s）。%s%s", filepath.Base(m.Path), m.ID, m.Path, where[m.There], why)
	}
	if !m.Occupied() && m.Box != "读不出" {
		why += m.ClientIssue
		if m.Client == "活着" && (m.Stray || m.Place != "本处" || m.Op == "stop" || m.Me == "停完") {
			why += "请关掉旧客户端。"
		}
		if len(m.Broken) > 0 {
			why += "请核实客户端已退出，把 " + strings.Join(m.Broken, "、") + " 挪到 " + task.Work("") + " 下另起一个名字。"
		}
	}
	if m.Box == "本号" && (m.There == "查不清" || m.There == "链接") {
		why += "请先恢复原位置。"
		if m.Me == "合并" && m.Op != "stop" {
			return why, ""
		}
	} else if v == "拒" && (m.Me == "合并" || m.Me == "在干" && m.Box == "本号" && m.Place == "本处") {
		return "信箱要等这件事停止后才能放开。", "stop"
	} else if m.Box == "本号" && m.Place == "异处" {
		why = "任务已搬家。" + why
	}
	switch {
	case m.Op == "release" && m.Me == "停完" && m.Box == "读不出":
		return why, ""
	case m.Op == "stop" || m.Me == "停完":
		return task.Mail("mailbox.json") + "：" + why, "release"
	case v == "失":
		return why + elsewhere(m) + "请先确认原任务不再使用这个信箱。", "release resume"
	case m.Occupied() && m.There == "在":
		return why + "它在用，", "等停"
	case m.Occupied():
		return why, m.Path
	case m.Box == "本号" && m.Place == "异处":
		return why, "find"
	case m.Box == "空的" || m.Box == "没有信箱":
		return task.Mail("mailbox.json") + " 缺少登记。" + why, "resume"
	case m.Box == "坏的" || m.Box == "有信" || m.Box == "别号":
		return task.Mail("mailbox.json") + "：信箱不可用。" + why, "release resume"
	default:
		return why, "resume"
	}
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
	v, m := handleMail(op, end, state, use)
	if op == "stop" {
		why, _ := mailText(m, v)
		return v, why
	}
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
		v = "疑"
	}
	if m.Retry && (op == "起来" || op == "复核") && (v == "疑" || v == "拒" || v == "先找") {
		v = "重看"
	}
	return v, m
}

// 放开不需要裁判继续轮询。停止时仍受整个收尾期限和父进程存活管道约束。
func releaseMail(op string, end time.Time) (string, string) {
	if end.IsZero() {
		end = time.Now().Add(2 * readLimit * time.Second)
	}
	for n := 1; ; n++ {
		v, why := mailAction(op, end, nil, nil)
		if v != "等" || n >= readLimit || time.Until(end) <= time.Second {
			return v, why
		}
		select {
		case <-task.ParentGone():
			return v, why
		case <-time.After(time.Second):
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
	error
	kind, next string
}

// 一批观察里收件、发布、轮询都可能碰到信箱。失败后至少隔一秒才再试。
func (j *runner) mail(op string, use func()) string {
	if time.Since(j.issues[mailSource].since) < time.Second {
		return "等"
	}
	j.mailOp = op
	v, m := handleMail(op, time.Now().Add(time.Second), j.State, use)
	why, next := mailText(m, v)
	if task.Orphaned() {
		return "等"
	}
	if v == "等" || v == "重看" {
		j.result(mailSource, mailTrouble{errors.New(why), v, next})
		if j.issues[mailSource].count != 0 || j.lockTimeout != "" {
			return "等"
		}
		return "疑"
	}
	delete(j.issues, mailSource)
	if why != "" || j.Mailbox != "" {
		j.record("mailbox", facts{ID: why, MailNext: next})
		if why != "" {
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
