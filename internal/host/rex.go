package host

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
		task.Check(task.ReadJSON(task.Dir+"host.json", &saved))
		if !saved.Matches() || saved.Blocks == nil || (saved.Mode != "none" && (saved.Rex == "" || saved.Server == "")) {
			task.Check(fmt.Errorf("%shost.json：任务登记不全或服务不匹配", task.Dir))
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
	if !h.HasBlock(block) {
		task.Check(fmt.Errorf("暂时找不到飞轮所在的窗格 %s", block))
	}

	delete(h.Pending, "run")
	h.Blocks["run"] = block
	h.Save()
}

func (h *Host) Save() { task.Save(task.Dir+"host.json", h) }
func (h *Host) rex(ctx context.Context, f *os.File, args ...string) ([]byte, error) {
	if h.Server == "" {
		panic("REX_SERVER 未设置")
	}
	run := task.Sync
	name, argv := h.Rex, append([]string{"--autostart=false"}, args...)
	if f != nil {
		run = task.Change
		// 调用者死后仍要由 Rex 持锁写完回执，不能改成由调用者转抄管道。
		name, argv = "/bin/sh", append([]string{"-c", `ulimit -f 4096 || exit 1; exec "$@"`, "fw", h.Rex}, argv...)
	}
	prepare := func(c *exec.Cmd) {
		c.Env = append(os.Environ(), "REX_SERVER="+h.Server)
		prepareChange(c, f, args[0])
	}
	task.Point("rex-" + args[0])
	return run(ctx, task.RexWait(), name, argv, prepare)
}

// 空参数列会话，给出会话编号则列其中的格子。
func (h *Host) list(ctx context.Context, session string) (map[string]bool, error) {
	kind, cmd := "session", []string{"ls", "--json"}
	if session != "" {
		kind, cmd = "block", []string{"block", "ls", "-s", session, "--json"}
	}
	// 空数组能证明没有，缺字段或 null 不能。
	// Rex 既会直接返回数组，也会用 sessions 或 blocks 包起来。
	reply, err := h.rex(ctx, nil, cmd...)
	if err != nil {
		return nil, fmt.Errorf("Rex 查询 %v：%w", cmd, err)
	}
	var envelope map[string]json.RawMessage
	if json.Unmarshal(reply, &envelope) == nil {
		reply = envelope[kind+"s"]
	}
	var rows []map[string]any
	if err := json.Unmarshal(reply, &rows); err != nil || rows == nil {
		return nil, fmt.Errorf("Rex %v 没有返回完整列表", cmd)
	}
	ids := map[string]bool{}
	for _, row := range rows {
		id, _ := row[kind+"_id"].(string)
		if id == "" || ids[id] {
			return nil, fmt.Errorf("Rex %v 的 %s_id 缺失或重复", cmd, kind)
		}
		ids[id] = true
	}
	return ids, nil
}

func prepareChange(c *exec.Cmd, f *os.File, action string) {
	if f == nil {
		return
	}
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if action == "block" {
		// 关格没有开窗回执，借同一个锁让接手的人知道命令仍在执行。
		c.ExtraFiles = []*os.File{f}
	} else {
		c.Stdout = f
	}
}

// 认领和退场依据进程自己报的格号，host.json 里的格号可能还没更新。
func (h *Host) HasBlock(id string) bool {
	if id == "" {
		task.Check(errors.New("run.json 缺少窗格编号"))
	}
	return h.visible(false, id)[id]
}

func interrupted(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func (h *Host) Visible(owned bool) map[string]bool {
	return h.visible(owned, "")
}

func (h *Host) visible(owned bool, target string) map[string]bool {
	if h.Mode == "none" {
		return map[string]bool{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), task.RexWait())
	defer cancel()
	visible := map[string]bool{}
	missing := func() bool {
		if target != "" {
			return !visible[target]
		}
		for _, panes := range []map[string]string{h.Blocks, h.Pending} {
			for _, id := range panes {
				if id != "" && !visible[id] {
					return true
				}
			}
		}
		return owned && h.OwnedRun != "" && !visible[h.OwnedRun]
	}
	original := h.Session
	listed := false
	if original != "" {
		blocks, err := h.list(ctx, original)
		if interrupted(err) {
			task.Check(err)
		}
		if err == nil {
			visible, listed = blocks, true
			if !missing() {
				return visible
			}
		}
	}
	sessions, err := h.list(ctx, "")
	task.Check(err)
	next := ""
	if visible[h.Blocks["run"]] || visible[h.Blocks["dev"]] {
		next = original
	}
	var unknown error
	for session := range sessions {
		if (session == original && listed) || !missing() {
			continue
		}
		blocks, err := h.list(ctx, session)
		if interrupted(err) {
			task.Check(err)
		}
		if err != nil {
			unknown = err
			continue
		}
		if target != "" && blocks[target] {
			h.Session = session
			return blocks
		}
		if blocks[h.Blocks["run"]] || (next == "" && blocks[h.Blocks["dev"]]) {
			next = session
		}
		maps.Copy(visible, blocks)
	}
	if missing() {
		task.Check(unknown)
	}
	if target != "" {
		return visible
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
		f, err := proc.Lock(receipt(role), time.Now().Add(time.Second))
		task.Check(err)
		defer f.Close()
		if h.HasBlock(id) {
			_, err = h.rex(context.Background(), f, "block", "close", id)
		}
		if err != nil {
			if interrupted(err) || h.HasBlock(id) {
				task.Check(fmt.Errorf("Rex block close %s：%w", id, err))
			}
		}
		h.Pending[role] = ""
		h.Save()
	}
}

// 只有拿到 run.lock 的裁判能认领。等开窗的 ctl 写完再读，免得盖掉刚到的回执。
func Claim() (*Host, error) { return ClaimFor("") }

func ClaimFor(retry string) (*Host, error) {
	end := time.Now().Add(2 * time.Second)
	lock, err := proc.Lock(task.Dir+"host.lock", end)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	h := Load(false)
	if err := h.RecoverOpen(end, retry); err != nil {
		return nil, err
	}
	h.claimBlock()
	return h, nil
}

// Rex 自己把开窗回执写到持锁的文件。调用者中途消失，接手者等命令退出再读。
func (h *Host) RecoverOpen(end time.Time, retry string) error {
	for role := range h.Pending {
		f, err := proc.Lock(receipt(role), end)
		if err != nil {
			return err
		}
		err = task.Try(func() { h.acceptOpen(role, retry == role || retry == "find") })
		f.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

type BadReceipt struct {
	Role string
	Err  error
}

func (e *BadReceipt) Error() string {
	return fmt.Sprintf("%s：%v，请找回或重开", receipt(e.Role), e.Err)
}

func (h *Host) acceptOpen(role string, retry bool) bool {
	type window struct {
		IDs []string `json:"block_ids"`
	}
	var out struct {
		window
		Session string   `json:"session_id"`
		Windows []window `json:"initial_windows"`
	}
	path := receipt(role)
	info, err := os.Stat(path)
	task.Check(err)
	if info.Size() == 0 {
		return false
	}
	b, err := task.ReadFile(path, 16<<20)
	task.Check(err)
	err = json.Unmarshal(b, &out)
	if len(out.Windows) > 0 {
		out.window = out.Windows[0]
	}
	if err == nil && (len(out.IDs) == 0 || out.IDs[0] == "" || (out.Session == "" && h.Session == "")) {
		err = errors.New("开窗回执缺少格号或会话号")
	}
	if err != nil {
		if !retry {
			task.Check(&BadReceipt{role, err})
		}
		// 只在明确要求重开时保留坏回执另查。读不到文件本身仍然不能猜。
		task.Check(os.Rename(path, path+".bad-"+task.Token()))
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
		if role != "run" {
			task.Remove(task.Dir + role + "-starting.json")
		}
		task.Point(role)
		task.Must(c.Start())
		go c.Wait()
		return nil
	}
	v := h.Visible(true)
	if _, pending := h.Pending[role]; !pending {
		h.begin(role, "")
	}
	f, err := proc.Lock(receipt(role), time.Now().Add(time.Second))
	if err != nil {
		return err
	}
	defer f.Close()
	if h.acceptOpen(role, false) {
		return nil
	}
	if role != "run" {
		task.Remove(task.Dir + role + "-starting.json")
	}
	var failed error
	open := func(cmd ...string) bool {
		cmd = append(cmd, "-c", task.Config.Tree, "--keep-open", "--shell=none", "--env", "FW_HOME="+h.Home, "--env", "REX_SERVER="+h.Server, "--env", "FW_HOST="+h.Mode, "--json", "--", task.Self)
		task.Point("truncate")
		_, err := f.Seek(0, 0)
		task.Must(err)
		task.Must(f.Truncate(0))
		_, failed = h.rex(context.Background(), f, append(cmd, args...)...)
		if interrupted(failed) {
			task.Check(fmt.Errorf("%s：Rex %s：%w", f.Name(), cmd[0], failed))
		}
		if h.acceptOpen(role, false) {
			return true
		}
		var exit *exec.ExitError
		if failed == nil {
			task.Check(fmt.Errorf("%s：Rex %s 未返回开窗回执", f.Name(), cmd[0]))
		}
		if !errors.As(failed, &exit) || exit.ExitCode() < 0 {
			task.Check(fmt.Errorf("%s：Rex %s 未返回开窗回执：%w", f.Name(), cmd[0], failed))
		}
		return false
	}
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
			return fmt.Errorf("Rex 无法新建会话：%w", failed)
		}
	} else if !ok {
		return fmt.Errorf("Rex 无法打开窗格：%w", failed)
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
	var last proc.Record
	registered := task.Read(task.Dir+"run.json", &last)
	if h.Mode != "none" {
		retry := ""
		if force {
			retry = "find"
		}
		task.Check(h.RecoverOpen(end, retry))
		_, pending := h.Pending["run"]
		v := h.Visible(true)
		visible := v[h.Blocks["run"]]
		if !force && !pending && !visible {
			return false
		}
		// 开窗已落盘但 run 可能还没有拿锁，先等它报到。
		if v[h.OwnedRun] && (!registered || last.Block != h.OwnedRun) {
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
	var registration error
	for end := time.Now().Add(task.RunWait()); ; time.Sleep(20 * time.Millisecond) {
		if proc.Running() {
			var run proc.Record
			registration = run.Load(task.Dir + "run.json")
			if registration == nil && run.Alive() {
				return true
			}
		}
		if !time.Now().Before(end) {
			break
		}
	}
	if !os.IsNotExist(registration) {
		task.Check(registration)
	}
	return false
}

func (h *Host) Matches() bool {
	mode, server := os.Getenv("FW_HOST"), os.Getenv("REX_SERVER")
	return h.Home == task.Home && (mode == "" || mode == h.Mode) && (server == "" || server == h.Server)
}
