package host

import (
	"cmp"
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

type Host struct {
	Home, Server, Mode, Rex, Session string
	Blocks                           map[string]string
	OwnedRun                         string
	Pending                          map[string]string
	Opened                           map[string]int64
}

func Load(open bool) *Host {
	h := &Host{Home: task.Home, Server: os.Getenv("REX_SERVER"), Mode: os.Getenv("FW_HOST"), Rex: os.Getenv("FW_REX"), Blocks: map[string]string{}}
	if open {
		h.Mode = cmp.Or(h.Mode, "rex")
		if h.Mode != "none" && h.Server == "" {
			panic("请设置 REX_SERVER")
		}
		if h.Rex == "" {
			path, _ := exec.LookPath("rex")
			h.Rex = cmp.Or(path, "/Applications/Rex.app/Contents/Helpers/Rex Server.rex/Contents/MacOS/rex")
		}
		h.Save()
	} else {
		var saved Host
		if !task.Read(task.Dir+"host.json", &saved) || !saved.Matches() {
			panic("任务不存在或服务不匹配")
		}
		h = &saved
	}
	if h.Pending == nil {
		h.Pending = map[string]string{}
	}
	if h.Opened == nil {
		h.Opened = map[string]int64{}
	}
	return h
}

func (h *Host) claimBlock() {
	block := os.Getenv("REX_BLOCK")
	if h.Mode == "none" || block == "" {
		return
	}
	if h.Session != "" && h.Blocks["run"] == block {
		return
	}

	// 开窗命令可能没来得及保存返回值。
	if h.Session == "" || !h.Visible(false)[block] {
		for id := range h.list("") {
			if h.list(id)[block] {
				h.Session = id
				break
			}
		}
		if h.Session == "" {
			panic("暂时找不到飞轮所在的会话")
		}
	}

	delete(h.Pending, "run")
	h.Blocks["run"] = block
	h.Save()
}

func (h *Host) Save() { task.Save(task.Dir+"host.json", h) }
func (h *Host) rex(v any, args ...string) bool {
	if h.Server == "" {
		panic("REX_SERVER 未设置")
	}
	c := exec.Command(h.Rex, append([]string{"--autostart=false"}, args...)...)
	c.Env = append(os.Environ(), "REX_SERVER="+h.Server)
	if f, ok := v.(*os.File); ok {
		c.Stdout = f
		task.Point("rex-" + args[0])
		return c.Run() == nil
	}
	task.Point("rex-" + args[0])
	b, e := c.Output()
	return e == nil && (v == nil || json.Unmarshal(b, v) == nil)
}

// 空参数列会话，给出会话编号则列其中的格子。
func (h *Host) list(session string) map[string]bool {
	kind, cmd := "session", []string{"ls", "--json"}
	if session != "" {
		kind, cmd = "block", []string{"block", "ls", "-s", session, "--json"}
	}
	var reply json.RawMessage
	if !h.rex(&reply, cmd...) {
		return nil
	}
	var envelope map[string]json.RawMessage
	if json.Unmarshal(reply, &envelope) == nil {
		reply = envelope[kind+"s"]
	}
	var rows []map[string]any
	if json.Unmarshal(reply, &rows) != nil {
		return nil
	}
	ids := map[string]bool{}
	for _, row := range rows {
		id, _ := row[kind+"_id"].(string)
		if id == "" {
			return nil
		}
		ids[id] = true
	}
	return ids
}

func (h *Host) missing(visible map[string]bool) bool {
	for _, panes := range []map[string]string{h.Blocks, h.Pending} {
		for _, id := range panes {
			if id != "" && !visible[id] {
				return true
			}
		}
	}
	return h.OwnedRun != "" && !visible[h.OwnedRun]
}

// nil 表示无法确认。只有服务明确列出了会话且旧会话已消失，才丢弃编号。
func (h *Host) Visible(required bool) map[string]bool {
	if h.Mode == "none" {
		return map[string]bool{}
	}
	var visible map[string]bool
	if h.Session != "" {
		visible = h.list(h.Session)
		if visible != nil && !h.missing(visible) {
			return visible
		}
	}
	// 标签可以带着格号换会话。合并可见性，开新格时跟随飞轮。
	sessions := h.list("")
	if sessions == nil {
		if required {
			panic("暂时连不上服务")
		}
		return nil
	}
	original := h.Session
	listed, unknown := visible != nil, false
	if visible == nil {
		visible = map[string]bool{}
	}
	next := ""
	if visible[h.Blocks["run"]] || visible[h.Blocks["dev"]] {
		next = original
	}
	for session := range sessions {
		if session == original && listed || !h.missing(visible) {
			continue
		}
		blocks := h.list(session)
		unknown = unknown || blocks == nil
		if blocks[h.Blocks["run"]] || next == "" && blocks[h.Blocks["dev"]] {
			next = session
		}
		maps.Copy(visible, blocks)
	}
	if unknown && h.missing(visible) && (sessions[original] || h.OwnedRun != "" || h.Pending["run"] != "") {
		return nil
	}
	h.Session = cmp.Or(next, original)
	if !sessions[h.Session] {
		h.Session = ""
		for role, id := range h.Blocks {
			if !visible[id] {
				h.Blocks[role] = ""
			}
		}
	}
	if task.Role == "judge" && h.Session != original {
		h.Save()
	}
	return visible
}
func receipt(role string) string { return task.Dir + role + "-open.json" }

// 旧格号和重开意图一起保存。Pending 里的格由飞轮关，不触发用户关格的暂停。
func (h *Host) begin(role, old string) {
	task.Put(receipt(role), nil, 0600)
	h.Pending[role] = old
	delete(h.Blocks, role)
	h.Save()
}

func (h *Host) Close(role string) {
	if h.Mode == "none" {
		return
	}
	if id, known := h.Blocks[role]; known {
		h.begin(role, id)
	}
	if id := h.Pending[role]; id != "" {
		if !h.rex(nil, "block", "close", id) {
			if v := h.Visible(true); v == nil || v[id] {
				panic("Rex 无法关闭旧窗格")
			}
		}
		h.Pending[role] = ""
	}
}

// 只有拿到 run.lock 的裁判能认领。等开窗的 ctl 写完再读，免得盖掉刚到的回执。
func Claim() (*Host, error) {
	end := time.Now().Add(2 * time.Second)
	lock, err := proc.Lock(task.Dir+"host.lock", end)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	h := Load(false)
	if err := h.recoverOpen(end); err != nil {
		return nil, err
	}
	h.claimBlock()
	return h, nil
}

// Rex 自己把开窗回执写到持锁的文件。调用者中途消失，接手者等命令退出再读。
func (h *Host) recoverOpen(end time.Time) error {
	for role := range h.Pending {
		f, err := proc.Lock(receipt(role), end)
		if err != nil {
			return err
		}
		h.acceptOpen(role)
		f.Close()
	}
	return nil
}

func (h *Host) acceptOpen(role string) bool {
	type window struct {
		IDs []string `json:"block_ids"`
	}
	var out struct {
		window
		Session string   `json:"session_id"`
		Windows []window `json:"initial_windows"`
	}
	if !task.Read(receipt(role), &out) {
		return false
	}
	if len(out.Windows) > 0 {
		out.window = out.Windows[0]
	}
	if len(out.IDs) == 0 || out.IDs[0] == "" {
		return false
	}
	h.Session = cmp.Or(out.Session, h.Session)
	h.Blocks[role] = out.IDs[0]
	h.Opened[role] = task.Now()
	if role == "run" {
		h.OwnedRun = h.Blocks[role]
	}
	delete(h.Pending, role)
	h.Save()
	return true
}

func (h *Host) Open(role string, n int) error {
	args := []string{"run", task.ID}
	if role != "run" {
		args = []string{"seat", task.ID, role, task.Num(n)}
	}
	if h.Mode == "none" {
		name := "run.out"
		if role != "run" {
			name = "seat-" + role + ".out"
		}
		task.Point("output")
		log, err := os.OpenFile(task.Dir+name, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
		task.Must(err)
		defer log.Close()
		c := exec.Command(task.Self, args...)
		c.Stdout, c.Stderr = log, log
		c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		c.Env = append(os.Environ(), "FW_HOME="+h.Home, "FW_HOST=none")
		task.Point(role)
		task.Must(c.Start())
		go c.Wait()
		return nil
	}
	if _, pending := h.Pending[role]; !pending {
		h.begin(role, "")
	}
	f, err := proc.Lock(receipt(role), time.Now().Add(time.Second))
	if err != nil {
		return err
	}
	defer f.Close()
	open := func(cmd ...string) bool {
		cmd = append(cmd, "-c", task.Config.Tree, "--keep-open", "--shell=none", "--env", "FW_HOME="+h.Home, "--env", "REX_SERVER="+h.Server, "--env", "FW_HOST="+h.Mode, "--json", "--", task.Self)
		task.Point("truncate")
		_, err := f.Seek(0, 0)
		task.Must(err)
		task.Must(f.Truncate(0))
		h.rex(f, append(cmd, args...)...)
		return h.acceptOpen(role)
	}
	v := h.Visible(true)
	ok := false
	if role == "dev" && v[h.Blocks["run"]] {
		ok = open("split", "-s", h.Session, "-b", h.Blocks["run"], "--split=left", "--ratio", "66", "--focus=false")
	} else if role == "run" && v[h.Blocks["dev"]] {
		ok = open("split", "-s", h.Session, "-b", h.Blocks["dev"], "--split=right", "--ratio", "34", "--focus=false")
	}
	title := map[string]string{"run": "做", "dev": "做", "plan": "聊"}[role]
	if !ok && h.Session != "" {
		ok = open("window", "new", title, "-s", h.Session, "--focus=false")
		if !ok {
			h.Visible(true) // 开窗前会话可能刚被关掉。
		}
	}
	if !ok && h.Session == "" {
		if !open("new", task.ID+" "+task.Config.Name, "--window", title) {
			panic("Rex 无法新建会话")
		}
	} else if !ok {
		panic("Rex 无法打开窗格")
	}
	return nil
}

// 只允许找回动作重新打开用户关掉的裁判格。
func (h *Host) Wake(force bool) bool {
	end := time.Now().Add(3 * time.Second)
	defer proc.MustLock(task.Dir+"host.lock", end).Close()
	if proc.Running() {
		return true
	}
	h = Load(false)
	if h.Mode != "none" {
		task.Must(h.recoverOpen(end))
		_, pending := h.Pending["run"]
		v := h.Visible(force)
		visible := v[h.Blocks["run"]]
		if v == nil && force && (h.OwnedRun != "" || h.Pending["run"] != "") {
			panic("暂时无法核对旧窗格")
		}
		if !force && (v == nil || !pending && !visible) {
			return false
		}
		// 开窗已落盘但 run 可能还没有拿锁，先等它报到。
		var last proc.Record
		if v[h.OwnedRun] && (!task.Read(task.Dir+"run.json", &last) || last.Block != h.OwnedRun) {
			for task.Now()-h.Opened["run"] < 3000 && !proc.Running() {
				time.Sleep(20 * time.Millisecond)
			}
		}
		if proc.Running() {
			return true
		}
		// 手动运行会改写 Blocks 和 run.json，只有开窗回执能证明归属。
		if old := cmp.Or(h.Pending["run"], h.OwnedRun); v[old] {
			h.begin("run", old)
			h.Close("run")
		}
	}
	task.Must(h.Open("run", 0))
	// run 先拿锁、登记，裁判才等这里的 host.lock。只看锁可能碰上另一位查询者。
	for end := task.Now() + 5000; task.Now() < end; time.Sleep(20 * time.Millisecond) {
		var run proc.Record
		if proc.Running() && task.Read(task.Dir+"run.json", &run) && run.Alive() {
			return true
		}
	}
	return false
}

func (h *Host) Matches() bool {
	mode, server := os.Getenv("FW_HOST"), os.Getenv("REX_SERVER")
	return h.Home == task.Home && (mode == "" || mode == h.Mode) && (server == "" || server == h.Server)
}
