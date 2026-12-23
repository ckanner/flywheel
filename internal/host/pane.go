package host

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// Block 只来自本代的开窗回执。认领、列格和客户端报到都不能填它。
type Pane struct {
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

func (h *Host) validate() {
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

// 开窗方持有 host.lock，接管后由持有 run.lock 的裁判更新。等过 CLI 后仍要验代。
func (h *Host) checkCurrent() {
	if !maps.Equal(Load(false).Panes, h.Panes) {
		task.Check(fmt.Errorf("%shost.json：开窗登记已变", task.Dir))
	}
}

func (p Pane) check(role string) {
	current := Load(false).Panes[role]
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
}

func (e *BadReceipt) Error() string {
	return fmt.Sprintf("%s：%v，请找回或重开", e.Path, e.Err)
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
	} else if succeeded || p.Phase == "empty" {
		// 明知命令成功却没有回执，接手时也不能当成尚未发出。
		if p.Phase != "empty" {
			p.Phase = "empty"
			h.Panes[role] = p
			h.Save()
		}
		err = errors.New("Rex 成功退出却未返回开窗回执")
	}
	if err != nil {
		if !retry {
			task.Check(&BadReceipt{role, p.Receipt(), err})
		}
		// 先留副本再改登记。中途退出，原件仍在，自动接管不会误读成空回执。
		task.Put(p.Receipt()+".bad", b, 0600)
	}
	if id == "" {
		p.Phase = "unknown"
	} else {
		p.Phase, p.Block = "ready", id
		h.Blocks[role], h.Session = id, session
	}
	h.Panes[role] = p
	h.Save()
	if err != nil {
		task.Remove(p.Receipt())
	}
	return id != ""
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
	if r.Read(p.Starting()) && r.Alive() && r.Block != "" && h.HasBlock(r.Block) && r.Alive() {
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
	h := Load(false)
	if err := h.Reconcile(end, retry); err != nil {
		return nil, err
	}
	h.claimBlock(block)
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

// 关飞轮格会挂断父进程。由收到停妥答复的 ctl 等父进程交回现场，再用剩下的时间关格。
func CloseStopped(end time.Time) string {
	// 本地模式也要等最后一次发布和退出登记，否则答复后目录还会变。
	err := proc.WaitStopped(end)
	var h Host
	if readErr := task.ReadJSON(task.Dir+"host.json", &h); readErr != nil {
		return fmt.Sprintf("任务已停止，无法核对 Rex 窗格：%v", readErr)
	}
	if h.Mode == "none" {
		return ""
	}
	if err == nil {
		err = task.Try(func() {
			task.Check(proc.CheckOriginal())
			h.checkCurrent()
		})
	}
	ctx, cancel := context.WithDeadline(context.Background(), end)
	defer cancel()
	var left []string
	for _, role := range []string{"dev", "plan", "run"} {
		p := h.Panes[role]
		if p.Block == "" && !p.awaitingReceipt() {
			continue
		}
		if err != nil || h.closeStoppedPane(ctx, role) != nil {
			left = append(left, cmp.Or(h.Panes[role].Block, p.Block, role+"（格号未确认）"))
		}
	}
	if len(left) != 0 {
		return "任务已停止，未确认关掉窗格 " + strings.Join(left, "、") + "。Rex 恢复后，格子里的程序会自己退出，把这几格关掉就行。"
	}
	if err != nil {
		return fmt.Sprintf("任务已停止，无法核对 Rex 窗格：%v", err)
	}
	return ""
}

func (h *Host) closeStoppedPane(ctx context.Context, role string) (err error) {
	// 停止已经办成，写关格登记失败也要继续试其余各格。
	defer func() {
		if e := recover(); e != nil {
			err = fmt.Errorf("%v", e)
		}
	}()
	task.Check(ctx.Err())
	h.Panes[role].closeChecked(ctx, h, role, nil)
	return nil
}

// 输掉互斥的进程只留凭据。由赢家收它的旧格，不能把赢家认领的位置一起撤掉。
func (h *Host) CloseLost(j *proc.Judge) {
	p := h.Panes["run"]
	if p.Block == "" || p.Block == h.Blocks["run"] {
		return
	}
	verified := func() bool {
		var lost proc.LostRun
		if !task.Read(p.Gen.Lost(), &lost) || !j.RunGen.Matches(lost.Winner) ||
			lost.Block != p.Block || lost.PID <= 1 || lost.Born <= 0 || lost.Alive() {
			return false
		}
		r := proc.Registration()
		return r.Matches(*j) &&
			r.Block == h.Blocks["run"] && r.Alive() && !task.Orphaned()
	}
	if verified() {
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
	if starter.Read(p.Starting()) || starter.Read(p.Gen.Lost()) {
		return !starter.Alive(), true, nil
	}
	return pid != 0, pid != 0, err
}

func (p Pane) close(h *Host, role string) {
	p.closeChecked(context.Background(), h, role, nil)
}

func (p Pane) closeChecked(ctx context.Context, h *Host, role string, winner func() bool) {
	end := time.Now().Add(time.Second)
	if deadline, ok := ctx.Deadline(); ok && deadline.Before(end) {
		end = deadline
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
	visible := h.hasBlock(ctx, p.Block)
	p.check(role)
	if winner != nil && !winner() {
		return
	}
	if visible && role == "run" {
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
			task.Check(fmt.Errorf("窗格 %s 的飞轮尚未确认退出，请查看 %srun.json", p.Block, task.Dir))
		}
	}
	if p.Phase == "ready" {
		p.Phase = "closing"
		h.Panes[role] = p
		if winner == nil {
			delete(h.Blocks, role)
		}
		h.Save()
	}
	if !visible {
		// 挪格时两次列格都可能漏看。保留旧代，换代前还要重新核对。
		if winner != nil {
			task.Remove(p.Gen.Lost())
		}
		return
	}
	task.Check(ctx.Err())
	_, err := h.rex(ctx, lock, "block", "close", p.Block)
	if err != nil {
		if interrupted(err) || h.hasBlock(ctx, p.Block) {
			task.Check(fmt.Errorf("Rex block close %s：%w", p.Block, err))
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
