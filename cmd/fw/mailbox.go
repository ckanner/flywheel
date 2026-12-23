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

func mailReason(m proc.MailEvidence, v string) string {
	release := "确认不再使用后执行 fw ctl release " + task.ShellArg(task.ID) + "。"
	if m.Op != "stop" && m.Me != "停完" {
		release += "再按继续。"
	}
	find := "请先执行 fw ctl find " + task.ShellArg(task.ID) + "。"
	detail := m.ClientIssue
	if m.Issue != "" {
		detail = strings.TrimSuffix(m.Issue, "。") + "。" + detail
	}
	if m.Home == "查不清" {
		return detail + "请恢复原位置或任务的 host.json。"
	}
	if m.Box == "读不出" && !m.Busy && !m.Moved && (v == "疑" || v == "活" || v == "停") {
		return detail + "请先修复权限或磁盘问题。"
	}
	owner := filepath.Base(m.Path)
	if m.Box == "本号" || m.Box == "别号" {
		where := map[string]string{
			"在":  "那一件还在。",
			"合并": "那一件已合并，还没停。", "停完": "那一件已停止，信箱还没放开。",
			"没了": "登记的目录已经没有了。", "空了": "目录里的两份编号文件都没有了。",
		}
		detail = fmt.Sprintf("信箱登记给 %s（编号 %s，目录 %s）。%s%s", owner, m.ID, m.Path, where[m.There], detail)
	}
	if m.Client == "查不清" && (m.Op == "stop" || m.Me == "停完") && v != "副" {
		// 修复文件、关掉客户端以后，也不能放开另一件正在用的信箱。
		fixed := m.MailScene
		fixed.Op, fixed.Me, fixed.Client = "release", "停完", "没了"
		if m.ClientIO && fixed.Verdict() == "放" {
			return detail + "修好后，" + release
		}
		if m.Box == "本号" {
			return detail
		}
	}
	switch v {
	case "副":
		return "这是复制品，原件在 " + m.Path + "。" + m.Issue
	case "失":
		return detail + elsewhere(m) + "请找回并停止原任务，或" + release
	case "停":
		switch m.Box {
		case "本号":
			return detail + release
		case "坏的", "有信":
			return task.Mail("mailbox.json") + "：无法确认归属。" + detail + release
		}
	case "占", "拒", "先找", "停留", "等", "活", "疑":
		switch {
		case m.Moved || m.Busy || m.Me == "编号坏了":
			return m.Issue
		case v == "拒" && (m.Me == "合并" || m.Box == "本号" && m.Place == "本处"):
			return "请先执行 fw ctl stop " + task.ShellArg(task.ID) + "。"
		case m.Box == "本号" && m.Place == "本处" && v != "停留":
			return detail + "请核实客户端登记，关掉旧客户端后再试。"
		case m.Box == "本号" && (m.There == "查不清" || m.There == "链接"):
			return detail + "请先恢复原位置。"
		case m.Box == "本号" && v != "停留" && m.Me != "停完":
			return "任务已搬家。" + detail + find
		case m.Box == "别号" && (v == "占" || v == "拒") && m.There != "停完":
			cmd := "fw ctl stop " + task.ShellArg(owner)
			if home := filepath.Dir(filepath.Dir(m.Path)); home != task.Home {
				cmd = "FW_HOME=" + task.ShellArg(home) + " " + cmd
			}
			return detail + "请执行 " + cmd + "。停不掉时，把该任务目录整个挪走，关掉客户端。" + release
		}
		return task.Mail("mailbox.json") + "：信箱不可用。" + detail + release
	}
	return ""
}

// 只在操作工作树文件时接住写盘错误。流水和现状写失败仍由父进程监管。
func writeMail(write func() error) (err error) {
	defer func() {
		if e := recover(); e != nil {
			if cause, ok := e.(error); ok {
				err = fmt.Errorf("%s：%w", task.Work(""), cause)
			} else {
				panic(e)
			}
		}
	}()
	return write()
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
		return fmt.Errorf("请检查 %s", ignore)
	}
	if v != "用" && v != "同" {
		task.Save(task.Mail("mailbox.json"), task.MailID()+" "+filepath.Clean(task.Dir))
	}
	return nil
}

// 人按的命令只等锁。自动接手和复核时，读写失败还不能说明信箱已经换了主人。
func mailAction(op string, end time.Time, state *task.State, use func()) (string, string) {
	auto := op == "起来" || op == "复核"
	failure := func(err error) (string, string) {
		if auto && proc.MailIO(err) {
			return "重看", err.Error()
		}
		return "疑", err.Error() + "。请修复后再试。"
	}
	if op != "复核" && op != "stop" && op != "release" {
		if err := os.Mkdir(filepath.Clean(task.Work("")), 0700); err != nil && !os.IsExist(err) {
			return failure(err)
		}
	}
	m, lock, err := proc.LockMail(op, end, state)
	if lock != nil {
		defer lock.Close()
	}
	v := m.Verdict()
	if err != nil && v != "副" && m.Home != "查不清" {
		if (v == "等" || v == "停留") && errors.Is(err, os.ErrDeadlineExceeded) {
			why := "等待信箱锁 " + task.Work("mailbox.lock")
			if op == "stop" {
				why += " 超时。请稍后执行 fw ctl release " + task.ShellArg(task.ID)
			}
			return "等", why
		}
		if v != "停" && v != "停留" {
			return failure(err)
		}
	}
	if auto && m.Retry && (v == "疑" || v == "拒" || v == "先找") {
		return "重看", m.Issue + m.ClientIssue
	}
	switch v {
	case "认", "用", "同", "搬", "搬停":
		switch {
		case use != nil:
			use()
		case op == "复核":
			err = writeMail(func() error { return hook.Flush(state) })
		default:
			err = writeMail(func() error { return claimMail(v) })
		}
		if err != nil {
			return failure(err)
		}
		if v == "搬停" {
			return v, "任务已搬家，" + m.ClientIssue + "请关闭后按继续。"
		}
	case "放", "停放":
		if err := renameExclusive(filepath.Clean(task.Mail("")), task.Work("released-"+task.Token())); err != nil {
			return "疑", err.Error() + "。请修复后执行 fw ctl release " + task.ShellArg(task.ID)
		}
	}
	why := mailReason(m, v)
	if v == "停" && m.Box == "读不出" {
		why += "修好后，确认信箱不再使用、客户端已退出，再执行 fw ctl release " + task.ShellArg(task.ID)
	}
	return v, why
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
	kind string
}

// 一批观察里收件、发布、轮询都可能碰到信箱。失败后至少隔一秒才再试。
func (j *runner) mail(op string, use func()) string {
	if time.Since(j.issues[mailSource].since) < time.Second {
		return "等"
	}
	j.mailOp = op
	v, why := mailAction(op, time.Now().Add(time.Second), j.State, use)
	if task.Orphaned() {
		return "等"
	}
	if v == "等" || v == "重看" {
		j.result(mailSource, mailTrouble{errors.New(why), v})
		if j.issues[mailSource].count != 0 || j.lockTimeout != "" {
			return "等"
		}
		return "疑"
	}
	delete(j.issues, mailSource)
	if j.Mailbox != why {
		j.record("mailbox", facts{ID: why})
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
