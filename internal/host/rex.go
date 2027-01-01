package host

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

type Host struct {
	// 裁判在两次存盘之间不占 host.lock。
	saved                                                  string
	lostAfter                                              time.Time
	Home, Server, Mode, Rex, Session, Instance, Task, Tree string
	// Blocks 只记使用位置。恢复后位置可能变，不会改变开窗归属。
	Blocks     map[string]string
	Panes      map[string]Pane
	Retired    map[task.Generation]string `json:",omitempty"`
	Notice     string                     `json:",omitempty"`
	Chat       bool                       `json:",omitempty"`
	WorkLayout bool                       `json:",omitempty"`
}

func FromEnv() *Host {
	h := &Host{Instance: task.MailID(), Blocks: map[string]string{}, Panes: map[string]Pane{}}
	h.Server, h.Rex = serverPath(os.Getenv("REX_SERVER")), absolute(os.Getenv("FW_REX"))
	h.Mode = cmp.Or(os.Getenv("FW_HOST"), "rex")
	h.terminal()
	if h.oldServer() {
		task.Check(errors.New("unix:// 后面要写全路径"))
	}
	if h.Mode != "none" && h.Server == "" {
		panic("请设置 REX_SERVER")
	}
	return h
}

func Load() *Host {
	// 读入前保持零值，登记没写的字段不能由调用者的环境补上。
	var h Host
	task.Check(task.ReadJSON(task.Dir+"host.json", &h))
	if err := task.Try(h.validate); err != nil {
		if task.Role == "ctl" && h.oldServer() {
			err = fmt.Errorf("%w，请停掉重开", err)
		}
		task.Check(err)
	}
	return &h
}

// 只认已核对的父进程登记的位置，不能从调用者的终端推断。
func (h *Host) claimBlock(block string) {
	if h.Mode == "none" || block == "" || (h.Session != "" && h.Blocks["run"] == block) {
		return
	}
	// 开窗回执可能还没存好。只认领位置，找回时仍靠回执认归属。
	if !h.visible(context.Background(), block)[block] {
		task.Check(fmt.Errorf("暂时找不到飞轮所在的窗格 %s", block))
	}
	h.Blocks["run"] = block
	h.Save()
}

// 查询可以中断。改动格子的命令交给 CLI 做完，调用者只放弃等待。
func (h *Host) rex(ctx context.Context, gen task.Generation, f *os.File, args ...string) ([]byte, error) {
	if h.Server == "" {
		task.Check(fmt.Errorf("%shost.json：缺少 Rex 服务地址", task.Dir))
	}
	name, argv := cmp.Or(h.Rex, bundledRex), append([]string{"--autostart=false"}, args...)
	if !filepath.IsAbs(name) {
		return nil, &os.PathError{Op: task.Dir + "host.json", Path: name, Err: errors.New("Rex 程序路径不是绝对路径")}
	}
	if f != nil {
		// 调用者死后仍要由 Rex 持锁写完回执，不能改成由调用者转抄管道。
		name, argv = "/bin/sh", append([]string{"-c", `ulimit -f 4096 || exit 1; exec "$@"`, "fw", name}, argv...)
	}
	prepare := func(c *exec.Cmd) {
		c.Env = append(task.ChildEnv(false), "REX_SERVER="+h.Server)
		prepareChange(c, f, args[0])
	}
	task.Point("rex-" + args[0])
	if f != nil {
		return task.Change(ctx, task.RexWait(), name, argv, prepare, gen.Receipt()+"."+task.Token()+".stderr", gen, mapAction(args))
	}
	return task.Sync(ctx, task.RexWait(), name, argv, prepare)
}

// 空参数列会话，给出会话编号则列其中的格子。
func (h *Host) list(ctx context.Context, session string) (map[string]bool, error) {
	kind, cmd := "session", []string{"ls", "--json"}
	if session != "" {
		kind, cmd = "block", []string{"block", "ls", "-s", session, "--json"}
	}
	// 只有明确返回的空列表才能证明没有格子。
	var envelope map[string]json.RawMessage
	reply, err := h.rex(ctx, "", nil, cmd...)
	if err != nil {
		return nil, fmt.Errorf("Rex 查询 %v：%w", cmd, err)
	}
	var rows []map[string]any
	if json.Unmarshal(reply, &envelope) != nil || json.Unmarshal(envelope[kind+"s"], &rows) != nil || rows == nil {
		return nil, badReply(cmd, reply, "缺少有效的 "+kind+"s 列表")
	}
	ids := map[string]bool{}
	for _, row := range rows {
		id, _ := row[kind+"_id"].(string)
		if id == "" || ids[id] {
			return nil, badReply(cmd, reply, kind+"_id 缺失或重复")
		}
		ids[id] = true
	}
	return ids, nil
}

func mapAction(args []string) string {
	if args[0] == "block" && len(args) > 1 {
		return args[1]
	}
	return args[0]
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
// 现状只需要判断自己那格是否还在。限时，列不清就仍用原来的诊断。
func (h Host) MissingRun(id string) bool {
	if h.Mode == "none" || id == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	return !h.hasBlock(ctx, id)
}

func (h Host) HasBlock(id string) bool {
	return h.hasBlock(context.Background(), id)
}

func (h Host) hasBlock(ctx context.Context, id string) bool {
	if id == "" {
		task.Check(errors.New("run.json 缺少窗格编号"))
	}
	return h.visible(ctx, id)[id]
}

func interrupted(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func (h *Host) Visible() map[string]bool {
	return h.visible(context.Background(), "")
}

func (h rexTerminal) visible(parent context.Context, target string) map[string]bool {
	ctx, cancel := context.WithTimeout(parent, task.RexWait())
	defer cancel()
	visible := map[string]bool{}
	missing := func() bool {
		if target != "" {
			return !visible[target]
		}
		for _, id := range h.Blocks {
			if id != "" && !visible[id] {
				return true
			}
		}
		return false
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
		h.checkCurrent()
		h.Save()
	}
	return visible
}

func badReply(cmd []string, reply []byte, why string) error {
	head := strings.TrimSpace(string(reply[:min(len(reply), 2000)]))
	msg := fmt.Sprintf("Rex 查询 %v：%s，收到：%s", cmd, why, cmp.Or(head, "（空）"))
	if len(msg) > 2000 {
		msg = strings.ToValidUTF8(msg[:1997], "") + "…"
	}
	return errors.New(strings.ToValidUTF8(msg, "?"))
}

// 旧服务会忽略不认识的参数，必须在建立任务之前问正在运行的服务。
func (h rexTerminal) checkVersion() {
	cmd := []string{"server", "status", "--json"}
	reply, err := h.rex(context.Background(), "", nil, cmd...)
	if err != nil {
		task.Check(fmt.Errorf("Rex 查询 %v：%w", cmd, err))
	}
	var status struct {
		Version  string `json:"rex_version"`
		Revision *int   `json:"api_revision"`
	}
	const need = "飞轮需要 Rex 1.1.0-preview.2 以上（接口版次至少 64）"
	if task.DecodeInput(reply, &status) != nil || status.Revision == nil {
		task.Check(badReply(cmd, reply, "缺少有效的 api_revision，"+need))
	}
	if *status.Revision < 64 {
		task.Check(fmt.Errorf("Rex 服务太旧：%s（接口版次 %d），%s", cmp.Or(status.Version, "未报 rex_version"), *status.Revision, need))
	}
	methods, err := h.rex(context.Background(), "", nil, "api", "list", "--quiet")
	if err != nil {
		task.Check(fmt.Errorf("Rex 无法列出接口：%w", err))
	}
	available := map[string]bool{}
	for line := range strings.Lines(string(methods)) {
		available[strings.TrimSpace(line)] = true
	}
	var missing []string
	for _, method := range []string{
		"session.create", "session.list", "session.list_blocks", "session.new_split",
		"session.new_window", "session.move_block", "session.new_layer",
		"session.focus_block", "session.zoom_block", "block.close", "block.method",
		"com.superlogical.terminal.format", "com.superlogical.terminal.program_status",
	} {
		if !available[method] {
			missing = append(missing, method)
		}
	}
	if len(missing) != 0 {
		task.Check(fmt.Errorf("Rex 缺少所需接口：%s", strings.Join(missing, "、")))
	}
}

func (h *Host) Register() {
	h.Tree = task.Config.Tree
	h.Chat = task.Config.Brief != ""
	task.Save(task.Dir+"mailbox.json", h.Instance)
	h.Save()
}

func (h *Host) Save() {
	if h.saved != "" {
		lock, err := proc.Lock(task.Dir+"host.lock", time.Now().Add(2*time.Second))
		task.Check(err)
		defer lock.Close()
		if string(task.JSON(Load())) != h.saved {
			task.Check(fmt.Errorf("%shost.json：登记已变，不能覆盖", task.Dir))
		}
	}
	h.Home, h.Task = task.Home, task.ID
	task.Save(task.Dir+"host.json", h)
	if h.saved != "" {
		h.saved = string(task.JSON(h))
	}
}

const bundledRex = "/Applications/Rex.app/Contents/Helpers/Rex Server.rex/Contents/MacOS/rex"

// 只固定明写的路径。默认位置随应用更新，不能写进登记。
func absolute(path string) string {
	if path == "" || filepath.IsAbs(path) {
		return path
	}
	path, err := filepath.Abs(path)
	task.Check(err)
	return path
}

// 裸路径里的 %20 可能就是文件名的一部分。
func serverPath(address string) string {
	if raw, ok := strings.CutPrefix(address, "unix://"); ok {
		if path, err := url.PathUnescape(raw); err == nil && strings.HasPrefix(path, "/") {
			return path
		}
	} else if strings.Contains(address, "/") && !strings.Contains(address, "://") {
		return absolute(address)
	}
	return address
}

// Rex 在列出新格子前就能启动程序。回执丢失时，本代上次起动也可能留下了格号。
func (h *Host) CheckBlock(gen task.Generation) {
	if h.Mode == "none" {
		return
	}
	block := os.Getenv("REX_BLOCK")
	if block == "" || !gen.Valid() {
		task.ExpiredPane()
	}
	f, err := proc.OpenLocked(gen.Receipt(), os.O_RDONLY, time.Now().Add(task.RexWait()))
	if f != nil {
		defer f.Close()
	}
	if proc.StopComplete() {
		task.Check(errors.New(proc.Stopped))
	}
	var id string
	if !os.IsNotExist(err) {
		task.Check(err)
		b, err := io.ReadAll(io.LimitReader(f, 16<<20))
		task.Check(err)
		id, _, _ = parseReceipt(b, h.Session)
	}
	if id == "" {
		var first proc.Record
		if err := first.Load(gen.Starting()); err != nil && !os.IsNotExist(err) {
			task.Check(brokenStarting(gen.Starting(), err))
		}
		id = first.Block
	}
	if id != "" && id != block {
		task.ExpiredPane()
	}
}

func brokenStarting(path string, err error) error {
	find := task.Ctl("find", task.ID, task.Home)
	if proc.MailIO(err) {
		return fmt.Errorf("%w，先修好 %s 的权限或磁盘，再执行 %s", err, path, find)
	}
	return fmt.Errorf("%w，确认进程已退出后关掉它那一格并把 %s 挪走，再执行 %s", err, path, find)
}
