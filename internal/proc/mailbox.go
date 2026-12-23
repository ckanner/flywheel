package proc

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/ckanner/flywheel/internal/task"
)

type MailScene struct {
	Op, Client, Box, Place, There, Home, Me string
	Stray, Moved, Busy                      bool
}

func (s MailScene) Occupied() bool {
	return s.Box == "别号" && (s.There == "在" || s.There == "合并")
}

// 先后与 mailbox_table_test.go、docs/files.md“信箱只归一件事”一致，改动时三处同步。
// 复制品 → 停止 → 终态 → 编号坏了 → 树换了 → 锁忙 → 其余。
func (s MailScene) Verdict() string {
	own := s.Box == "本号"
	away := own && s.Place == "异处"
	gone := slices.Contains([]string{"没了", "换号", "空了"}, s.There)
	unknown := s.There == "查不清" || s.There == "链接"
	if s.Home == "还在" || (away && !gone && !unknown) {
		return "副"
	}
	if s.Home == "查不清" {
		return "疑"
	}
	if s.Op == "stop" {
		switch {
		case away && unknown:
			return "疑"
		case !own || away:
			return "停"
		case s.Busy || s.Client != "没了":
			return "停留"
		default:
			return "停放"
		}
	}
	switch s.Me {
	case "合并":
		if s.Op == "release" || s.Op == "resume" {
			return "拒"
		}
		return "合"
	case "停完":
		if s.Op != "release" {
			return "已停"
		}
	case "编号坏了":
		return "拒"
	}
	if s.Moved && s.Me != "停完" {
		return "疑"
	}
	if s.Busy {
		return "等"
	}
	if s.Op == "release" {
		switch {
		case s.Box == "没有信箱":
			return "空"
		case s.Occupied():
			if s.Me == "停完" {
				return "归"
			}
			return "拒"
		case own && !away && s.Me != "停完":
			return "拒"
		case s.Client == "活着":
			return "活"
		case s.Box == "读不出" || s.Client != "没了":
			return "疑"
		case away && (!gone || s.Me != "停完"):
			return "拒"
		default:
			return "放"
		}
	}
	switch s.Box {
	case "没有信箱", "空的":
		if s.Op != "复核" {
			return "认"
		}
	case "别号":
		if gone {
			return "失"
		}
		if !unknown {
			return "占"
		}
	case "本号":
		if away {
			if !gone {
				return "疑"
			}
			if s.Op != "find" {
				return "先找"
			}
			if s.Client == "活着" {
				return "搬停"
			}
			if s.Client == "没了" {
				return "搬"
			}
			return "疑"
		}
		if s.Client == "没了" {
			return "用"
		}
		if s.Client == "活着" && !s.Stray {
			return "同"
		}
		fallthrough
	case "有信", "坏的":
		if s.Client == "活着" {
			return "活"
		}
	}
	return "疑"
}

type MailEvidence struct {
	MailScene
	ID, Path, Issue, ClientIssue string
	Retry                        bool
}

// JSON 解析失败也带 PathError。文件和目录用反时已知道路径不对，也不用再等。
func MailIO(err error) bool {
	var errno syscall.Errno
	return errors.As(err, &errno) && errno != syscall.EISDIR && errno != syscall.ENOTDIR
}

func (m *MailEvidence) location() {
	info, err := os.Lstat(m.Path)
	switch {
	case os.IsNotExist(err):
		m.There = "没了"
		if m.Box == "本号" && (m.Op == "复核" || m.Op == "起来") {
			m.Retry, m.Issue = true, err.Error()
		}
		return
	case err != nil:
		m.There, m.Issue, m.Retry = "查不清", err.Error(), m.Box == "本号"
		return
	case info.Mode()&os.ModeSymlink != 0:
		m.There, m.Issue = "链接", "任务目录是链接，不支持"
		return
	case !info.IsDir():
		m.There, m.Issue = "查不清", "登记位置不是目录"
		return
	}
	if task.SameDir(info) {
		m.Place = "本处"
		if m.Box == "本号" {
			m.There = "在"
			return
		}
	}
	var id string
	var h struct{ Instance, Task string }
	a, b := m.Path+"/mailbox.json", m.Path+"/host.json"
	e, f := task.ReadJSON(a, &id), task.ReadJSON(b, &h)
	if e == nil && !task.ValidInstance(id) {
		e = fmt.Errorf("%s 编号无效", a)
	}
	if f == nil {
		switch {
		case h.Task == "":
			f = fmt.Errorf("%s 缺少 Task（任务名）", b)
		case h.Task != filepath.Base(m.Path):
			f = fmt.Errorf("%s 登记的是 %s，目录名却是 %s", b, h.Task, filepath.Base(m.Path))
		case !task.ValidInstance(h.Instance):
			f = fmt.Errorf("%s 缺少有效的 Instance（任务编号）", b)
		}
	}
	switch {
	case os.IsNotExist(e) && os.IsNotExist(f):
		m.There = "空了"
		return
	case e != nil && f != nil:
		m.There, m.Issue = "查不清", fmt.Sprintf("%v，%v", e, f)
		m.Retry = m.Box == "本号" && (MailIO(e) || MailIO(f))
		return
	case e == nil && f == nil && h.Instance != id:
		m.There, m.Issue = "查不清", fmt.Sprintf("%s 写的是 %s，%s 写的是 %s。请核对两份编号。", a, id, b, h.Instance)
		return
	case e != nil:
		id = h.Instance
		m.Issue = fmt.Sprintf("%s 不可用（%v）。", a, e)
	case f != nil:
		m.Issue = fmt.Sprintf("%s 不可用（%v）。", b, f)
	}
	m.There = "在"
	if id != m.ID {
		m.There = "换号"
		m.Issue += " 原位置已经是另一件任务，编号 " + id + "。"
		return
	}
	if m.Box == "别号" {
		m.There = mailStatus(m.Path, m.There)
	}
}

func (m *MailEvidence) owner() {
	path := task.Mail("mailbox.json")
	var raw string
	err := task.ReadJSON(path, &raw)
	if os.IsNotExist(err) {
		files, e := os.ReadDir(task.Mail(""))
		switch {
		case os.IsNotExist(e):
			m.Box = "没有信箱"
			m.Retry, m.Issue = true, e.Error()
		case e != nil:
			m.Box, m.Issue, m.Retry = "读不出", e.Error(), MailIO(e)
		case !slices.ContainsFunc(files, func(f os.DirEntry) bool {
			tmp, _ := filepath.Match("mailbox.json.?*.tmp", f.Name())
			return !tmp || !f.Type().IsRegular()
		}):
			m.Box = "空的"
		default:
			m.Box, m.Issue = "有信", "有通信文件，却没有信箱登记。"
		}
		return
	}
	if err != nil {
		m.Box, m.Issue = "坏的", err.Error()
		if MailIO(err) {
			m.Box, m.Retry = "读不出", true
		}
		return
	}
	m.ID, m.Path, _ = strings.Cut(raw, " ")
	if !task.ValidInstance(m.ID) || !filepath.IsAbs(m.Path) || filepath.Clean(m.Path) != m.Path || filepath.Base(filepath.Dir(m.Path)) != "tasks" {
		m.Box, m.Issue = "坏的", path+" 编号或任务目录无效"
		return
	}
	m.Box = "别号"
	if m.ID == task.MailID() {
		m.Box = "本号"
	}
	m.location()
}

func (r Record) CheckAlive() (alive bool, err error) {
	err = protect(func() { alive = r.Alive() })
	return
}

// 读不出一个座位时仍要检查另一个，能报出在场的进程号就一起报。
func (m *MailEvidence) clients() {
	retry := true
	for _, role := range []string{"dev", "plan"} {
		file := task.Mail(role + ".json")
		var c Client
		err := task.ReadJSON(file, &c)
		if os.IsNotExist(err) {
			continue
		}
		readFailed := MailIO(err)
		if err == nil && (c.PID <= 1 || c.Born <= 0 || !filepath.IsAbs(c.Home) || !c.SeatGen.Valid() || c.Launch < 1) {
			err = fmt.Errorf("客户端登记不完整")
		}
		var alive, lookupFailed bool
		if err == nil {
			alive, err = c.CheckAlive()
			lookupFailed = err != nil
		}
		if alive {
			if m.Client != "查不清" {
				m.Client = "活着"
			}
			info, e := os.Stat(filepath.Join(c.Home, "tasks", task.ID))
			var local Client
			if e != nil && !os.IsNotExist(e) {
				err = e
			} else if e != nil || !task.SameDir(info) {
				m.Stray = true
			} else if e = task.ReadJSON(SeatPath(role, c.Launch), &local); e != nil && !os.IsNotExist(e) {
				err = e
			} else if local.Record != c.Record {
				m.Stray = true
			}
			m.ClientIssue += fmt.Sprintf(" %s 客户端进程 %d 还在向 %s 报信，请关闭后再试。", role, c.PID, c.Home)
		}
		if err != nil {
			m.Client = "查不清"
			m.ClientIssue += fmt.Sprintf(" %s：%v。", file, err)
			if readFailed {
				m.ClientIssue += "请先修复权限或磁盘问题。"
			} else if !lookupFailed && !MailIO(err) {
				retry = false
				m.ClientIssue += "请核实客户端已退出，把该文件挪到 " + task.Work("") + " 下另起一个名字。"
			}
		}
	}
	// 已读到错主或损坏的登记，不因附带的进程查询失败而推迟处理。
	if m.Box == "本号" && m.Place == "本处" && !m.Moved && m.Me == "在干" && m.Client == "查不清" {
		m.Retry = retry
	}
}

// 信箱可能被清空或另有主人。备份里留下的 Home 仍能指出原件。
func inspectOwner(op string) MailEvidence {
	m := MailEvidence{MailScene: MailScene{Op: op, Place: "异处", Client: "没了", Me: "在干"}}
	m.owner()
	if task.Instance() == "" || (m.Box == "本号" && m.Place == "本处") || m.Verdict() == "副" {
		return m
	}
	var h struct{ Home, Task, Instance string }
	path := task.Dir + "host.json"
	if err := task.ReadJSON(path, &h); err != nil {
		m.Home, m.Issue, m.Retry = "查不清", err.Error(), MailIO(err)
	} else if !filepath.IsAbs(h.Home) || filepath.Base(h.Task) != h.Task || h.Task == "" || h.Instance != task.Instance() {
		m.Home, m.Issue = "查不清", path+" 的 Home、Task 或 Instance 无效"
	} else {
		other := MailEvidence{MailScene: MailScene{Box: "本号"}, ID: h.Instance, Path: filepath.Join(h.Home, "tasks", h.Task)}
		other.location()
		switch {
		case other.Place == "本处":
		case other.There == "在":
			m.Home, m.Path, m.Issue = "还在", other.Path, other.Issue
		case other.There == "查不清" || other.There == "链接":
			m.Home, m.Issue, m.Retry = "查不清", other.Path+"："+other.Issue, other.Retry
		default:
			m.Home = "没有"
		}
	}
	return m
}

func CheckOriginal() error {
	if task.Instance() == "" {
		return nil
	}
	m := inspectOwner("stop")
	switch m.Verdict() {
	case "副":
		return fmt.Errorf("这是复制品，原件在 %s。%s", m.Path, m.Issue)
	case "疑":
		return fmt.Errorf("无法核对原件 %s：%s。请先恢复原位置或任务的 host.json", m.Path, m.Issue)
	}
	return nil
}

// 裁判用刚重放的状态，命令行只能看最后一次发布的现状。
func InspectMail(op string, state *task.State) MailEvidence {
	m := inspectOwner(op)
	if m.Home == "查不清" || m.Verdict() == "副" {
		return m
	}
	if state != nil {
		if state.StopComplete {
			m.Me = "停完"
		} else if state.Gate.Done {
			m.Me = "合并"
		}
	} else if op == "find" || op == "release" {
		m.Me = mailStatus(task.Dir, m.Me)
	}
	if op != "stop" && task.Role != "job" {
		if err := task.CheckInstance(op == "release"); err != nil {
			m.Me, m.Issue, m.Retry = "编号坏了", err.Error(), MailIO(err)
		} else if task.FixedTree != "" && m.Me != "停完" {
			var spec struct{ Tree string }
			if err := task.ReadJSON(task.Dir+"spec.json", &spec); err != nil {
				m.Moved, m.Issue, m.Retry = true, err.Error(), MailIO(err)
			} else if spec.Tree != task.FixedTree {
				m.Moved, m.Retry, m.Issue = true, false, fmt.Sprintf("规格里的工作树是 %s，建立时是 %s。请恢复 spec.json 再继续", spec.Tree, task.FixedTree)
			}
		}
	}
	m.clients()
	return m
}

func LockMail(op string, end time.Time, state *task.State) (MailEvidence, *os.File, error) {
	f, err := Lock(task.Work("mailbox.lock"), time.Now().Add(min(time.Second, time.Until(end))))
	m := InspectMail(op, state)
	if err != nil {
		if os.IsNotExist(err) && m.Box == "没有信箱" && (op == "release" || op == "stop") {
			return m, nil, nil
		}
		m.Busy = true
		return m, nil, err
	}
	if !task.Current() {
		f.Close()
		return m, nil, fmt.Errorf("原任务目录已换：%s", task.Dir)
	}
	return m, f, nil
}

// 座位登记和放开共用一把锁。等锁期间登记可能已经变了。
func UseMail() (*os.File, error) {
	m, f, err := LockMail("复核", time.Now().Add(time.Second), nil)
	if err != nil {
		return nil, err
	}
	switch m.Verdict() {
	case "用", "同":
		return f, nil
	}
	f.Close()
	return nil, fmt.Errorf("请核对信箱 %s，登记位置 %s。%s%s", task.Mail(""), m.Path, m.Issue, m.ClientIssue)
}

// 停止的决定早于收尾。不能用刚收到 stop 的现状替它放开。
func mailStatus(dir, otherwise string) string {
	var s struct {
		Gate                  struct{ Done bool }
		Stopped, StopComplete bool
	}
	if task.ReadJSON(filepath.Join(dir, "state.json"), &s) == nil {
		if s.StopComplete {
			return "停完"
		}
		if s.Gate.Done && !s.Stopped {
			return "合并"
		}
	}
	return otherwise
}
