package host

import (
	"bytes"
	"os"
	"regexp"
	"time"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 和换代一起保存，接手者只清这里记过的代，不按目录名猜归属。
func (h *Host) retire(role string) {
	p := h.Panes[role]
	if p.Gen == "" {
		return
	}
	if h.Retired == nil {
		h.Retired = make(map[task.Generation]string)
	}
	if _, ok := h.Retired[p.Gen]; !ok {
		h.Retired[p.Gen] = p.Block
	}
	if p.Phase == "attached" {
		h.Notice = "旧的那格没有回执，飞轮不关，请自己看一眼"
		h.Retired[p.Gen] = h.Blocks[role]
	}
}

func (h *Host) Collect(stopped bool) {
	active := make(map[task.Generation]bool)
	for role, p := range h.Panes {
		if stopped && h.Mode == "none" {
			h.retire(role)
		} else {
			active[p.Gen] = true
		}
	}
	// 只能在没人持有开窗锁时回收发布登记之前遗下的空目录。核对在锁内重读的登记。
	h.collectUnpublished(active)
	// 每眼至多额外查一次 Rex。不为清旧目录延误停止。
	queried := false
	gone := func(block string) bool {
		if h.Mode == "none" {
			return block == ""
		}
		if block == "" {
			return true
		}
		if stopped || queried {
			return false
		}
		queried = true
		return !h.HasBlock(block)
	}
	for g, block := range h.Retired {
		if !g.Valid() || active[g] {
			continue
		}
		task.Try(func() {
			localRun := stopped && h.Mode == "none" && h.Panes["run"].Gen.Matches(g)
			if h.discard(g, block, localRun, gone) {
				// 随下一次开关格一并存盘。先退出也只会再核对一次。
				delete(h.Retired, g)
			}
		})
	}
}

func (h *Host) discard(g task.Generation, block string, localRun bool, gone func(string) bool) bool {
	dir, err := task.Lstat(g.PaneDir())
	if err != nil || !dir.IsDir() {
		return os.IsNotExist(err)
	}
	path := g.Receipt()
	if info, err := task.Lstat(path); !os.IsNotExist(err) {
		if err != nil || !info.Mode().IsRegular() {
			return false
		}
		f, err := proc.Lock(path, time.Time{})
		if err != nil {
			return false
		}
		defer f.Close()
		b, err := task.ReadFile(path, 16<<20)
		if err != nil {
			return false
		}
		if len(b) != 0 {
			id, _, err := parseReceipt(b, h.Session)
			if err != nil {
				backup, e := task.ReadFile(path+".bad", 16<<20)
				if e != nil || !bytes.Equal(b, backup) {
					return false
				}
			} else {
				if block != "" && id != block {
					return false
				}
				block = id
			}
		}
	}
	block, idle := h.retiredBlock(g, block, localRun)
	if !idle || !gone(block) {
		return false
	}
	h.checkCurrent()
	// Rex 交回回执后，格子里的 shell 可能到列格期间才写下号码。
	for _, path := range []string{g.ExecPID(), g.ExecPID() + ".tmp"} {
		if info, err := task.Lstat(path); !os.IsNotExist(err) {
			if err != nil || !info.Mode().IsRegular() || block == "" {
				return false
			}
		}
	}
	// 确认格子已关才能丢弃残缺的临时号码。真正的读取错误仍由外层保留现场。
	pid, _ := execPID(g)
	if proc.Lookup(pid).Born != 0 {
		return false
	}
	// 列格时进程也可能已把临时号码换成正式登记。
	if current, idle := h.retiredBlock(g, block, localRun); !idle || current != block {
		return false
	}
	return g.DiscardPane()
}

func (h *Host) retiredBlock(g task.Generation, block string, localRun bool) (string, bool) {
	for _, path := range []string{g.Starting(), g.Lost()} {
		info, err := task.Lstat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() {
			return "", false
		}
		var r proc.LostRun
		if !task.Read(path, &r) || r.PID <= 1 || r.Born <= 0 || (path == g.Lost() && !r.Winner.Valid()) {
			return "", false
		}
		// 本地模式已停妥，只剩答复后才退的父进程，没有要靠这份登记去关的格子。
		if r.Alive() && !(localRun && path == g.Starting() && r.PID == os.Getppid() && r.Record == proc.Registration().Record) {
			return "", false
		}
		if h.Mode != "none" && r.Block == "" && block == "" {
			return "", false
		}
		if h.Mode != "none" && r.Block != "" {
			if block != "" && block != r.Block {
				return "", false
			}
			block = r.Block
		}
	}
	return block, true
}

var receiptGeneration = regexp.MustCompile(`^[0-9]+-[0-9a-f]{1,16}$`)

func (h *Host) collectUnpublished(active map[task.Generation]bool) {
	entries, err := task.ReadDir(task.Dir + "panes")
	if err != nil {
		return
	}
	var lock *os.File
	defer func() {
		if lock != nil {
			lock.Close()
		}
	}()
	for _, entry := range entries {
		g := task.Generation(entry.Name())
		if !entry.IsDir() || !receiptGeneration.MatchString(entry.Name()) || active[g] {
			continue
		}
		if _, ok := h.Retired[g]; ok {
			continue
		}
		if lock == nil {
			if lock, err = proc.Lock(task.Dir+"host.lock", time.Time{}); err != nil {
				return
			}
			if task.Try(h.checkCurrent) != nil {
				return
			}
		}
		// 未发布的一代只能有空回执。其他名字、链接、进程和命令凭据一律留着。
		children, err := task.ReadDir(g.PaneDir())
		if err != nil || len(children) > 1 {
			continue
		}
		if len(children) == 1 {
			if children[0].Name() != "receipt.json" || !children[0].Type().IsRegular() {
				continue
			}
			info, err := task.Lstat(g.Receipt())
			if err != nil || !info.Mode().IsRegular() || info.Size() != 0 {
				continue
			}
		} else if !task.ValidInstance(entry.Name()) {
			continue
		}
		task.Try(func() { h.discard(g, "", false, func(id string) bool { return id == "" }) })
	}
}
