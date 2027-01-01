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
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// Block 只来自本代的开窗回执。认领、列格和客户端报到都不能填它。
type Pane struct {
	Reason closeReason `json:",omitzero"`
	Gen    task.Generation
	Phase  string
	Block  string
	Launch int
}

func (p Pane) Receipt() string  { return p.Gen.Receipt() }
func (p Pane) Starting() string { return p.Gen.Starting() }

func (p Pane) awaitingReceipt() bool {
	return p.Phase == "opening" || p.Phase == "empty"
}

func (p Pane) Unsettled() bool {
	switch p.Phase {
	case "opening", "empty", "unknown", "closing", "closed":
		return true
	}
	return false
}

func (h *Host) Unsettled() bool {
	for role, p := range h.Panes {
		if p.awaitingReceipt() || (p.Unsettled() && h.Blocks[role] == "") {
			return true
		}
	}
	return false
}

func (h *Host) oldServer() bool { return h.Mode != "none" && strings.HasPrefix(h.Server, "unix://") }

func (h *Host) validate() {
	if h.Home == "" || h.Task != task.ID || h.Blocks == nil || h.Mode == "" || h.Mode != "none" && h.Server == "" {
		task.Check(fmt.Errorf("%shost.json：任务登记不全", task.Dir))
	}
	h.terminal()
	if h.oldServer() {
		task.Check(fmt.Errorf("%shost.json：这件事是旧程序开的", task.Dir))
	}
	if h.Panes == nil {
		task.Check(fmt.Errorf("%shost.json：缺少开窗登记", task.Dir))
	}
	seen := map[task.Generation]bool{}
	for role, p := range h.Panes {
		valid := (role == "run" || role == "dev" || role == "plan") && p.Gen.Valid() && !seen[p.Gen]
		switch p.Phase {
		case "opening", "empty", "unknown", "attached", "local", "closed":
			valid = valid && p.Block == ""
		case "ready", "closing":
			valid = valid && p.Block != ""
		default:
			valid = false
		}
		if !valid {
			task.Check(fmt.Errorf("%shost.json：%s 开窗登记不完整或代号重复", task.Dir, role))
		}
		seen[p.Gen] = true
	}
}

// 等过 CLI 后仍要验代。
func (h *Host) checkCurrent() {
	if !maps.Equal(Load().Panes, h.Panes) {
		task.Check(fmt.Errorf("%shost.json：开窗登记已变", task.Dir))
	}
}

func (p Pane) check(role string) {
	current := Load().Panes[role]
	if !current.Gen.Matches(p.Gen) || current != p {
		task.Check(fmt.Errorf("%shost.json：%s 开窗登记已变", task.Dir, role))
	}
}

func (p Pane) lock(role string, end time.Time) *os.File {
	if p.awaitingReceipt() {
		_, err := task.Stat(p.Receipt())
		task.Check(err)
	} else {
		task.Mk(filepath.Dir(p.Receipt()))
	}
	f, err := proc.Lock(p.Receipt(), end)
	if errors.Is(err, os.ErrDeadlineExceeded) || errors.Is(err, syscall.EWOULDBLOCK) {
		var c task.PaneChange
		if task.ReadJSON(p.Gen.RexChange(), &c) == nil && c.PID > 1 && c.Born > 0 && c.Alive() {
			task.Check(fmt.Errorf("%s 的 Rex %s 命令正在执行，进程 %d，启动于 %s：%w", role, c.Action, c.PID, time.Unix(0, c.Born).Format("2006-01-02 15:04:05"), err))
		}
	}
	task.Check(err)
	if err := task.Try(func() { p.check(role) }); err != nil {
		f.Close()
		task.Check(err)
	}
	return f
}

type BadReceipt struct {
	Role, Path string
	Err        error
	running    string
}

func (e *BadReceipt) detail() string { return fmt.Sprintf("%s：%v", e.Path, e.Err) }
func (e *BadReceipt) Error() string  { return e.detail() + e.running }

func checkOpening() string {
	return "。请先核对格子，再执行 " + task.Ctl("find", task.ID, task.Home)
}

func parseReceipt(b []byte, session string) (string, string, error) {
	type window struct {
		IDs []string `json:"block_ids"`
	}
	var out struct {
		window
		Session string   `json:"session_id"`
		Windows []window `json:"initial_windows"`
	}
	err := json.Unmarshal(b, &out)
	if len(out.Windows) > 0 {
		out.window = out.Windows[0]
	}
	session = cmp.Or(out.Session, session)
	if err == nil && (len(out.IDs) == 0 || out.IDs[0] == "" || session == "") {
		err = errors.New("开窗回执缺少格号或会话号")
	}
	if err != nil {
		return "", "", err
	}
	return out.IDs[0], session, nil
}

// 只有持有本代回执锁才能判读。空文件也可能是开窗方在发命令之前退出。
func (p Pane) resolve(h *Host, role string, retry, succeeded bool) bool {
	b, err := task.ReadFile(p.Receipt(), 16<<20)
	task.Check(err)
	p.check(role)
	var id, session string
	if len(b) != 0 {
		id, session, err = parseReceipt(b, h.Session)
	} else if succeeded || p.Phase == "empty" || sent(p.Gen) {
		// 明知命令成功却没有回执，接手时也不能当成尚未发出。
		if p.Phase != "empty" {
			p.Phase = "empty"
			h.Panes[role] = p
			h.Save()
		}
		why := "命令已发出，未返回开窗回执，格子可能已开"
		if succeeded {
			why = "Rex 成功退出却未返回开窗回执"
		}
		err = fmt.Errorf("%s %s", role, why)
	}
	if err != nil {
		if !retry {
			bad := &BadReceipt{Role: role, Path: p.Receipt(), Err: err}
			if len(b) == 0 {
				bad.running = checkOpening()
			}
			task.Check(bad)
		}
		// 先留副本再改登记。中途退出，原件仍在，自动接管不会误读成空回执。
		task.Put(p.Receipt()+".bad", b, 0600)
	}
	if id == "" {
		p.Phase = "unknown"
	} else {
		p.Phase, p.Block = "ready", id
		h.Blocks[role], h.Session = cmp.Or(h.Blocks[role], id), session
	}
	h.Panes[role] = p
	h.Save()
	if err != nil {
		task.Remove(p.Receipt())
	}
	return id != ""
}

func sent(g task.Generation) bool {
	_, err := task.Lstat(g.RexChange())
	if os.IsNotExist(err) {
		return false
	}
	task.Check(err)
	return true
}
func (h *Host) Reconcile(end time.Time, retry string) error {
	return task.Try(func() {
		for role, p := range h.Panes {
			p.reconcile(h, role, end, retry == role || retry == "find")
		}
	})
}

func (p Pane) reconcile(h *Host, role string, end time.Time, retry bool) {
	if p.awaitingReceipt() {
		defer p.lock(role, end).Close()
		p.resolve(h, role, retry, false)
	}
	h.attach(role)
}

// 回执不明时，活着的本代进程可以证明它正在使用哪一格，不能证明那一格归谁。
func (h *Host) attach(role string) {
	p := h.Panes[role]
	if p.Phase != "unknown" {
		return
	}
	var r proc.Record
	if err := r.Load(p.Starting()); err != nil {
		if os.IsNotExist(err) {
			return
		}
		task.Check(brokenStarting(p.Starting(), err))
	}
	if r.Alive() && r.Block != "" && h.HasBlock(r.Block) && r.Alive() {
		p.check(role)
		p.Phase = "attached"
		h.Panes[role], h.Blocks[role] = p, r.Block
		h.Save()
	}
}

func ClaimFor(retry, block string) (*Host, error) {
	end := time.Now().Add(2 * time.Second)
	lock, err := proc.Lock(task.Dir+"host.lock", end)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	h := Load()
	if err := h.Reconcile(end, retry); err != nil {
		return nil, err
	}
	h.claimBlock(block)
	h.saved = string(task.JSON(h))
	return h, nil
}

func (h *Host) Close(role string) {
	if h.Mode == "none" {
		return
	}
	p := h.Panes[role]
	if p.awaitingReceipt() {
		p.reconcile(h, role, time.Now().Add(time.Second), false)
		return
	}
	switch p.Phase {
	case "ready", "closing":
		p.close(h, role)
	case "attached":
		p.check(role)
		h.retire(role)
		p.Phase = "closed"
		h.Panes[role] = p
		delete(h.Blocks, role)
		h.Save()
	}
}

// 同一角色可能同时留下接手的格子和回执那一格。命令和出路在显示时再配。
type closeReason struct {
	Owned, Other  string
	Late, Offline bool
	ToldAt        int64
	Acked         bool
}

func (r *closeReason) try(ctx context.Context, fn func()) error {
	err := ctx.Err()
	if err == nil {
		err = proc.Protect(fn)
	}
	if err == nil {
		return nil
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) {
		r.Late = true
	} else if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() == 4 {
		r.Offline = true
	}
	return err
}

// 关飞轮格会挂断父进程。收到停妥答复，再等父进程和开格命令交回现场。
func CloseStopped(start, end time.Time) string {
	warning, _ := closeStopped(start, end, true)
	return warning
}

// CloseStoppedWith 延后记录“格号未确认”的已送达时刻，等话送出去再调用返回的函数。
func CloseStoppedWith(start, end time.Time) (string, func()) {
	return closeStopped(start, end, false)
}

func closeStopped(start, end time.Time, markNow bool) (string, func()) {
	err := proc.WaitStopped(end)
	if err != nil {
		err = fmt.Errorf("父进程尚未确认退出：%w", err)
	} else if lock, e := proc.Lock(task.Dir+"host.lock", end); e != nil {
		err = fmt.Errorf("%w，可能还有正在开的格子", e)
	} else {
		defer lock.Close()
		err = proc.CheckOriginal()
	}
	return stoppedPanes(start, end, err, markNow)
}

func PaneWarning() string {
	warning, _ := stoppedPanes(time.Time{}, time.Time{}, nil, true)
	return warning
}

// 只有拿到锁并给出关格期限的 stop 可以更新登记。state 只读上次的结果。
func stoppedPanes(start, end time.Time, blocked error, markNow bool) (string, func()) {
	noop := func() {}
	var h Host
	err := proc.Protect(func() {
		task.Check(task.ReadJSON(task.Dir+"host.json", &h))
		h.validate()
		if task.Instance() != "" && (h.Instance != task.Instance() || !filepath.IsAbs(h.Tree)) {
			task.Check(fmt.Errorf("%shost.json：任务编号或工作树不完整", task.Dir))
		}
	})
	blocked = errors.Join(blocked, err)
	if h.Mode == "none" {
		if blocked != nil {
			return "任务已停止，" + blocked.Error(), noop
		}
		return "", noop
	}
	closePanes := !end.IsZero() && blocked == nil
	ctx, cancel := context.WithDeadline(context.Background(), end)
	defer cancel()
	stopCmd := task.Ctl("stop", task.ID, task.Home)
	var notes, left []string
	var told map[string]task.Generation
	late, offline, changed := errors.Is(blocked, os.ErrDeadlineExceeded), false, false
	for _, role := range []string{"dev", "plan", "run"} {
		p, using := h.Panes[role], h.Blocks[role]
		r := p.Reason
		var closeErr error
		var bad *BadReceipt
		if closePanes {
			keep := r
			r = closeReason{}
			if p.Block == "" {
				r.ToldAt, r.Acked = keep.ToldAt, keep.Acked
			}
			if p.Block != "" || p.awaitingReceipt() {
				if closeErr = r.try(ctx, func() { p.closeChecked(ctx, &h, role, nil) }); closeErr != nil {
					if errors.As(closeErr, &bad) {
						r.Owned = "：" + bad.detail()
					} else {
						r.Owned = "：" + closeErr.Error()
					}
				}
				p, using = h.Panes[role], h.Blocks[role]
			}
		}
		if p.Block != "" {
			// 列格没看见不等于关了：格号留着，话里不提，再停再查。
			if r.Owned != "" || p.Phase != "closing" {
				left = append(left, p.Block+r.Owned)
				offline = offline || r.Offline
			}
		} else if p.awaitingReceipt() || p.Phase == "unknown" || p.Phase == "attached" && using == "" {
			if !closePanes && p.Phase == "empty" {
				// Older stopped records included the running task's recovery command.
				r.Owned = strings.TrimSuffix(r.Owned, checkOpening())
			}
			if closePanes && ctx.Err() == nil && !late && !r.Late && !r.Offline && (closeErr == nil || bad != nil) && !r.Acked {
				if r.ToldAt != 0 && start.UnixNano() > r.ToldAt {
					r.Acked = true
				} else if markNow {
					r.ToldAt = time.Now().UnixNano()
				} else {
					if told == nil {
						told = map[string]task.Generation{}
					}
					told[role] = p.Gen
				}
			}
			if !r.Acked {
				notes = append(notes, role+" 格号未确认"+r.Owned+"，请自己看一眼有没有多出来的格子，看过以后再执行 "+stopCmd+"，就不再提")
			}
		}
		if using != "" && using != p.Block {
			visible := true
			if closePanes {
				var query closeReason
				if err := query.try(ctx, func() { visible = h.hasBlock(ctx, using) }); err != nil {
					r.Other = "：" + err.Error()
				}
				r.Late = r.Late || query.Late
			}
			if visible {
				notes = append(notes, using+" 不是飞轮开的，飞轮不关"+r.Other)
			} else {
				delete(h.Blocks, role)
				changed = true
				if p.Phase == "attached" {
					p.Phase = "closed"
				}
			}
		}
		if p.Gen != "" {
			p.Reason = r
			changed = changed || p != h.Panes[role]
			h.Panes[role] = p
		}
		late = late || r.Late
	}
	if closePanes && changed {
		blocked = proc.Protect(h.Save)
	}
	if blocked != nil {
		notes = append(notes, "窗格无法核对："+blocked.Error())
	}
	if len(left) > 0 {
		when := ""
		if offline {
			when = "Rex 恢复后，"
		}
		notes = append(notes, "飞轮开的这些窗格还没确认关掉："+strings.Join(left, "；")+"。"+when+"格子里的程序看到任务已停止会自己退出，关掉以后再执行 "+stopCmd+"，就不再提")
	}
	if late {
		notes = append(notes, "时间不够，请再执行 "+stopCmd)
	}
	if len(notes) == 0 {
		return "", noop
	}
	mark := noop
	if closePanes && len(told) > 0 {
		mark = func() {
			proc.Protect(func() {
				lock, err := proc.Lock(task.Dir+"host.lock", time.Now().Add(max(time.Until(end), time.Second)))
				if err != nil {
					return
				}
				defer lock.Close()
				task.Check(proc.CheckOriginal())
				var current Host
				task.Check(task.ReadJSON(task.Dir+"host.json", &current))
				current.validate()
				now := time.Now().UnixNano()
				dirty := false
				for role, gen := range told {
					p := current.Panes[role]
					if p.Gen == gen && p.Block == "" && !p.Reason.Acked && p.Reason.ToldAt < now {
						p.Reason.ToldAt = now
						current.Panes[role] = p
						dirty = true
					}
				}
				if dirty {
					current.Save()
				}
			})
		}
	}
	return "任务已停止，" + strings.Join(notes, "。") + "。", mark
}

// 输掉互斥的进程只留凭据。由赢家收它的旧格，不能把赢家认领的位置一起撤掉。
func (h *Host) CloseLost(j *proc.Judge) {
	p := h.Panes["run"]
	if p.Block == "" || p.Block == h.Blocks["run"] || time.Now().Before(h.lostAfter) {
		return
	}
	verified := func() bool {
		var lost proc.LostRun
		if !task.Read(p.Gen.Lost(), &lost) || !lost.Winner.Valid() ||
			lost.Block != p.Block || lost.PID <= 1 || lost.Born <= 0 || lost.Alive() {
			return false
		}
		r := proc.Registration()
		return r.Matches(*j) &&
			r.Block == h.Blocks["run"] && r.Alive() && !task.Orphaned()
	}
	if verified() {
		// 旧格正在挪动时，别的会话可能也列不出。证据不丢，隔一段时间再核。
		h.lostAfter = time.Now().Add(3 * time.Second)
		p.closeChecked(context.Background(), h, "run", verified)
	}
}

// 只有 exec 前的号码时，只能证明它已消失。号码被复用也先等，不能凭它发信号。
func execPID(g task.Generation) (int, error) {
	path := g.ExecPID()
	b, err := task.ReadFile(path, 32)
	if os.IsNotExist(err) {
		// shell 可能写完号码、还没改名就退出，格子却仍然留着。
		path += ".tmp"
		b, err = task.ReadFile(path, 32)
	}
	if os.IsNotExist(err) {
		return 0, nil
	}
	task.Check(err)
	number, complete := strings.CutSuffix(string(b), "\n")
	pid, err := strconv.Atoi(number)
	if err != nil || !complete || pid <= 1 || pid > 1<<31-1 {
		return 0, fmt.Errorf("%s：起动进程号不完整", path)
	}
	return pid, nil
}

func (p Pane) StarterExited() (exited, known bool, err error) {
	pid, err := execPID(p.Gen)
	if proc.Lookup(pid).Born != 0 {
		return false, true, nil
	}
	var starter proc.Record
	if loadErr := starter.Load(p.Starting()); loadErr == nil {
		return !starter.Alive(), true, nil
	} else if !os.IsNotExist(loadErr) {
		task.Check(brokenStarting(p.Starting(), loadErr))
	}
	if starter.Read(p.Gen.Lost()) {
		return !starter.Alive(), true, nil
	}
	return pid != 0, pid != 0, err
}

func (p Pane) close(h *Host, role string) {
	p.closeChecked(context.Background(), h, role, nil)
}

func (p Pane) closeChecked(ctx context.Context, h *Host, role string, winner func() bool) {
	end, stopped := ctx.Deadline()
	if !stopped {
		end = time.Now().Add(time.Second)
	}
	lock := p.lock(role, end)
	defer lock.Close()
	if p.awaitingReceipt() {
		if !p.resolve(h, role, false, false) {
			return
		}
		p = h.Panes[role]
	}
	// 上一条关格命令可能刚做完才放锁，锁前看到的格子已经不在了。
	var visible bool
	if winner != nil {
		if task.Try(func() { visible = h.hasBlock(ctx, p.Block) }) != nil {
			return
		}
	} else {
		visible = h.hasBlock(ctx, p.Block)
	}
	p.check(role)
	if winner != nil && !winner() {
		return
	}
	if visible && role == "run" && !stopped {
		// 回执证明格子的来历，不能证明等锁期间没人接手这一格。
		if r := proc.Registration(); r.Block == p.Block && r.Alive() {
			return
		}
		// 等锁或挪格之后才重新看见它，关之前也要有起动者已退的凭据。
		exited, _, err := p.StarterExited()
		task.Check(err)
		if !exited {
			if winner != nil {
				return
			}
			task.Check(fmt.Errorf("窗格 %s 的飞轮尚未确认退出，登记在 %srun.json", p.Block, task.Dir))
		}
	}
	if stopped {
		task.Check(proc.CheckOriginal())
	}
	if p.Phase == "ready" {
		p.Phase = "closing"
		h.Panes[role] = p
		if winner == nil && h.Blocks[role] == p.Block {
			delete(h.Blocks, role)
		}
		h.Save()
	}
	if !visible {
		// 挪格时两次列格都可能漏看。保留旧代，换代前还要重新核对。
		return
	}
	task.Check(ctx.Err())
	_, err := h.rex(ctx, p.Gen, lock, "block", "close", p.Block)
	if err != nil {
		// 复查本身也可能失败，不能让它盖掉 Rex 已经给出的原因。
		visible := true
		var query error
		if !interrupted(err) {
			query = task.Try(func() { visible = h.hasBlock(ctx, p.Block) })
		}
		if visible {
			task.Check(fmt.Errorf("Rex block close %s：%w", p.Block, errors.Join(err, query)))
		}
		return
	}
	p.check(role)
	h.retire(role)
	if winner == nil {
		p.Phase, p.Block = "closed", ""
		h.Panes[role] = p
	} else {
		delete(h.Panes, role)
	}
	h.Save()
}
