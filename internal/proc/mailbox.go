package proc

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ckanner/flywheel/internal/task"
)

type MailScene struct {
	Op, Client, Box, Place, There, Home, Me string
	Stray, Moved, Busy                      bool
}

// 查不清的主人仍可能在干活。只有能排除这一点，才能建议动它的客户端。
func (s MailScene) CanTouch() bool {
	return s.Box == "没有信箱" || s.Box == "空的" || s.Box == "本号" && s.Place == "本处" ||
		(s.Box == "本号" || s.Box == "别号") && slices.Contains([]string{"停完", "没了", "空了", "换号"}, s.There)
}

func (s MailScene) Unnamed() bool {
	return s.Box == "坏的" || s.Box == "有信"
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
	switch {
	case s.Me == "合并" && (s.Op == "release" || s.Op == "resume"):
		return "拒"
	case s.Me == "合并":
		return "合"
	case s.Me == "停完" && s.Op != "release":
		return "已停"
	case s.Me == "编号坏了":
		return "拒"
	case s.Moved && s.Me != "停完":
		return "疑"
	case s.Busy:
		return "等"
	case s.Me == "查不清":
		return "疑"
	case s.Op == "release":
		switch {
		case s.Box == "没有信箱":
			return "空"
		case s.Box == "别号" && s.Me == "停完":
			return "归"
		case s.Me == "停完" && s.Unnamed() || s.Box == "别号" && unknown:
			return "疑"
		case s.Box == "别号" && !s.CanTouch() || own && !away && s.Me != "停完":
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
	switch {
	case (s.Box == "没有信箱" || s.Box == "空的") && s.Op != "复核":
		return "认"
	case s.Box == "别号" && gone:
		return "失"
	case s.Box == "别号" && !unknown:
		return "占"
	case away && !gone:
		return "疑"
	case away && s.Op != "find":
		return "先找"
	case away && s.Client == "活着":
		return "搬停"
	case away && s.Client == "没了":
		return "搬"
	case own && s.Client == "没了":
		return "用"
	case own && s.Client == "活着" && !s.Stray:
		return "同"
	case (own || s.Unnamed()) && s.Client == "活着":
		return "活"
	}
	return "疑"
}

type MailEvidence struct {
	MailScene
	ID, Path, Issue, ClientIssue  string
	Err                           error `json:"-"`
	Failed, Retry, ClientIO, Live bool
	Broken                        []string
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
		m.There, m.Issue, m.Err, m.Retry = "查不清", err.Error(), err, m.Box == "本号" && task.ReadIO(err)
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
		m.There, m.Issue, m.Err = "查不清", fmt.Sprintf("%v，%v", e, f), errors.Join(e, f)
		m.Retry = m.Box == "本号" && (task.ReadIO(e) || task.ReadIO(f))
		return
	case e == nil && f == nil && h.Instance != id:
		m.There, m.Issue = "查不清", fmt.Sprintf("%s 写的是 %s，%s 写的是 %s。", a, id, b, h.Instance)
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
		var err error
		if m.There, err = mailStatus(m.Path, m.There); err != nil {
			m.Issue += err.Error()
		}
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
			m.Box, m.Issue, m.Err, m.Retry = "读不出", e.Error(), e, task.ReadIO(e)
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
		if task.ReadIO(err) {
			m.Box, m.Err, m.Retry = "读不出", err, true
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
	err = Protect(func() { alive = r.Alive() })
	return
}

// 读不出一个座位时仍要检查另一个，能报出在场的进程号就一起报。
func (m *MailEvidence) clients() {
	for _, role := range []string{"dev", "plan"} {
		file := task.Mail(role + ".json")
		var c Client
		err := task.ReadJSON(file, &c)
		if os.IsNotExist(err) {
			continue
		}
		if err == nil && (c.PID <= 1 || c.Born <= 0 || !filepath.IsAbs(c.Home) || !c.SeatGen.Valid() || c.Launch < 1) {
			err = fmt.Errorf("客户端登记不完整")
		}
		var alive bool
		if err == nil {
			alive, err = c.CheckAlive()
		} else if !task.ReadIO(err) {
			m.Broken = append(m.Broken, file)
		}
		if alive {
			m.Live = true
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
			m.ClientIssue += fmt.Sprintf(" %s 客户端进程 %d 还在向 %s 报信。", role, c.PID, c.Home)
		}
		if err != nil {
			m.Client = "查不清"
			m.ClientIssue += fmt.Sprintf(" %s：%v。", file, err)
			m.ClientIO = m.ClientIO || task.ReadIO(err)
		}
	}
	// 已读到错主或损坏的登记，不因附带的进程查询失败而推迟处理。
	if m.Box == "本号" && m.Place == "本处" && !m.Moved && m.Me == "在干" && m.Client == "查不清" {
		m.Retry = len(m.Broken) == 0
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
		m.Home, m.Path, m.Issue, m.Err, m.Retry = "查不清", task.Dir, err.Error(), err, task.ReadIO(err)
	} else if !filepath.IsAbs(h.Home) || filepath.Base(h.Task) != h.Task || h.Task == "" || h.Instance != task.Instance() {
		m.Home, m.Path, m.Issue = "查不清", task.Dir, path+" 的 Home、Task 或 Instance 无效"
	} else {
		other := MailEvidence{MailScene: MailScene{Box: "本号"}, ID: h.Instance, Path: filepath.Join(h.Home, "tasks", h.Task)}
		if other.Path == m.Path {
			other.There, other.Place, other.Issue, other.Err, other.Retry = m.There, m.Place, m.Issue, m.Err, m.Retry
		} else {
			other.location()
		}
		switch {
		case other.Place == "本处":
		case other.There == "在":
			m.Home, m.Path, m.Issue = "还在", other.Path, other.Issue
		case other.There == "查不清" || other.There == "链接":
			m.Home, m.Issue, m.Err, m.Retry = "查不清", other.Path+"："+other.Issue, other.Err, other.Retry
		default:
			m.Home = "没有"
		}
	}
	return m
}

var ErrCopy = errors.New("这是复制品")

func (m MailEvidence) CopyError() error {
	return fmt.Errorf("%w，原件在 %s。%s", ErrCopy, m.Path, m.Issue)
}

func CheckOriginal() error {
	if task.Instance() == "" {
		return nil
	}
	m := inspectOwner("stop")
	switch m.Verdict() {
	case "副":
		return m.CopyError()
	case "疑":
		if m.Retry && m.Err != nil {
			return fmt.Errorf("无法核对原件 %s：%w", m.Path, m.Err)
		}
		return fmt.Errorf("无法核对原件 %s：%s", m.Path, m.Issue)
	}
	return nil
}

// 裁判用刚重放的状态，命令行只能看最后一次发布的现状。
func InspectMail(op string, state *task.State) MailEvidence {
	m := inspectOwner(op)
	if m.Verdict() == "副" {
		return m
	}
	switch {
	case state != nil && state.StopComplete:
		m.Me = "停完"
	case state != nil && state.Gate.Done:
		m.Me = "合并"
	case state == nil && (op == "find" || op == "release"):
		var err error
		if m.Me, err = mailStatus(task.Dir, m.Me); err != nil {
			m.Issue, m.Retry = UnreadableStop(err), task.ReadIO(err)
		}
	}
	if m.Home == "查不清" || m.Me == "查不清" {
		return m
	}
	if op != "stop" && task.Role != "job" && m.Me == "在干" {
		if err := task.CheckInstance(op == "release"); err != nil {
			m.Me, m.Issue, m.Retry = "编号坏了", err.Error(), task.ReadIO(err)
		} else if task.FixedTree != "" {
			var spec struct{ Tree string }
			if err := task.ReadJSON(task.Dir+"spec.json", &spec); err != nil {
				m.Moved, m.Issue, m.Retry = true, err.Error(), task.ReadIO(err)
			} else if spec.Tree != task.FixedTree {
				m.Moved, m.Retry, m.Issue = true, false, fmt.Sprintf("规格里的工作树是 %s，建立时是 %s", spec.Tree, task.FixedTree)
			}
		}
	}
	// 登记读不出时，客户端也可能属于正在干活的别人。
	if (m.Box == "本号" || op != "stop" && m.Me != "停完") && (m.CanTouch() || m.Unnamed()) {
		m.clients()
	}
	return m
}

func LockMail(op string, end time.Time, state *task.State) (MailEvidence, *os.File, error) {
	var err error
	var f *os.File
	if op != "复核" && op != "stop" && op != "release" {
		err = os.Mkdir(filepath.Clean(task.Work("")), 0700)
	}
	if err == nil || os.IsExist(err) {
		f, err = Lock(task.Work("mailbox.lock"), time.Now().Add(min(time.Second, time.Until(end))))
	}
	m := InspectMail(op, state)
	if os.IsNotExist(err) && m.Box == "没有信箱" && (op == "release" || op == "stop") {
		return m, nil, nil
	}
	if f != nil && !task.Current() {
		f.Close()
		return m, nil, fmt.Errorf("原任务目录已换：%s", task.Dir)
	}
	m.Busy = err != nil
	return m, f, err
}

// 座位登记和放开共用一把锁。等锁期间登记可能已经变了。
func UseMail() (*os.File, error) {
	for n := 1; ; n++ {
		m, f, err := LockMail("复核", time.Now().Add(time.Second), nil)
		if v := m.Verdict(); err == nil && (v == "用" || v == "同") {
			return f, nil
		}
		if f != nil {
			f.Close()
		}
		if err != nil {
			if !task.ReadIO(err) || !task.RetryWait(n, time.Time{}) {
				return nil, err
			}
			continue
		}
		if !m.Retry || m.Box == "没有信箱" || !task.RetryWait(n, time.Time{}) {
			return nil, fmt.Errorf("信箱 %s 不可用，登记位置 %s。%s%s", task.Mail(""), m.Path, m.Issue, m.ClientIssue)
		}
	}
}

// 停止的决定早于收尾。不能用刚收到 stop 的现状替它放开。
func mailStatus(dir, otherwise string) (string, error) {
	done, err := readStop(dir)
	if err != nil {
		return "查不清", err
	}
	if done {
		return "停完", nil
	}
	var s struct {
		Gate    struct{ Done bool }
		Stopped bool
	}
	if task.ReadJSON(filepath.Join(dir, "state.json"), &s) == nil && s.Gate.Done && !s.Stopped {
		return "合并", nil
	}
	return otherwise, nil
}
