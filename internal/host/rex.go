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

	"github.com/ckanner/flywheel/internal/task"
)

type Host struct {
	Home, Server, Mode, Rex, Session, Instance, Task, Tree string
	// Blocks 只记使用位置。手动认领会改变位置，不会改变开窗归属。
	Blocks  map[string]string
	Panes   map[string]Pane
	Retired map[task.Generation]string `json:",omitempty"`
	Notice  string                     `json:",omitempty"`
}

func Load(open bool) *Host {
	h := &Host{
		Instance: task.MailID(),
		Server:   os.Getenv("REX_SERVER"),
		Mode:     os.Getenv("FW_HOST"),
		Rex:      os.Getenv("FW_REX"),
		Blocks:   map[string]string{},
		Panes:    map[string]Pane{},
	}
	if open {
		h.Mode = cmp.Or(h.Mode, "rex")
		if h.Mode != "none" && h.Server == "" {
			panic("请设置 REX_SERVER")
		}
		if h.Rex == "" {
			path, _ := exec.LookPath("rex")
			h.Rex = cmp.Or(path, "/Applications/Rex.app/Contents/Helpers/Rex Server.rex/Contents/MacOS/rex")
		}
		h.initialize()
		h.Save()
	} else {
		var saved Host
		task.Check(task.ReadJSON(task.Dir+"host.json", &saved))
		if !saved.Matches() || saved.Blocks == nil || (saved.Mode != "none" && (saved.Rex == "" || saved.Server == "")) {
			task.Check(fmt.Errorf("%shost.json：任务登记不全或服务不匹配", task.Dir))
		}
		h = &saved
	}
	h.validate()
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
	if !h.visible(block)[block] {
		task.Check(fmt.Errorf("暂时找不到飞轮所在的窗格 %s", block))
	}

	// 只认领位置。找回时还要靠原来的回执认出由飞轮开的旧格。
	h.Blocks["run"] = block
	h.Save()
}

// 查询可以中断。改动格子的命令交给 CLI 做完，调用者只放弃等待。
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
func (h Host) HasBlock(id string) bool {
	if id == "" {
		task.Check(errors.New("run.json 缺少窗格编号"))
	}
	return h.visible(id)[id]
}

func interrupted(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func (h *Host) Visible() map[string]bool {
	return h.visible("")
}

func (h *Host) visible(target string) map[string]bool {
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

func (h *Host) initialize() {
	h.Tree = task.Config.Tree
	task.Save(task.Dir+"mailbox.json", h.Instance)
}

func (h *Host) Save() {
	h.Home, h.Task = task.Home, task.ID
	task.Save(task.Dir+"host.json", h)
}

func (h *Host) Matches() bool {
	mode, server := os.Getenv("FW_HOST"), os.Getenv("REX_SERVER")
	return h.Home != "" && h.Task == task.ID && (mode == "" || mode == h.Mode) && (server == "" || server == h.Server)
}
