package proc

import (
	"errors"
	"fmt"
	"os"
	"sync/atomic"
	"time"

	"github.com/ckanner/flywheel/internal/task"
	"golang.org/x/sys/unix"
)

func Registration() RunRecord {
	var r RunRecord
	path := task.Dir + "run.json"
	if task.Read(path, &r) && (!r.Gen.Valid() || (r.JudgeGen != "" && !r.JudgeGen.Valid()) || r.PID <= 1 || r.Born <= 0) {
		task.Check(fmt.Errorf("%s：父进程登记不完整", path))
	}
	return r
}

func (r RunRecord) Matches(j Judge) bool {
	return r.Gen.Matches(j.RunGen) && r.JudgeGen.Matches(j.Gen) && r.Record == j.Parent
}

func (r RunRecord) child() (Judge, bool) {
	var j Judge
	ok := r.JudgeGen != "" && task.Read(task.Dir+"judge.json", &j) && r.Matches(j) && j.Alive()
	return j, ok
}

func (r RunRecord) HasChild() bool {
	_, ok := r.child()
	return ok
}

func OldJudgePhase() string {
	var r RunRecord
	if task.ReadJSON(task.Dir+"run.json", &r) != nil {
		return ""
	}
	if j, ok := r.child(); ok && j.Phase != "" {
		return j.Phase
	}
	return ""
}

const (
	Closing    = "收尾"
	probeScan  = 20 * time.Millisecond
	probeRetry = 40 * time.Millisecond
)

func probeWait() time.Duration { return max(300*time.Millisecond, task.RunWait()/10) }

type Answer struct {
	JudgeGen    task.Generation
	RunGen      task.Generation `json:",omitempty"`
	Ready       bool
	Cleanup     bool
	CleanupHold bool `json:",omitempty"`
	Mailbox     bool
	Waiting     bool
	Held        bool `json:",omitempty"`
	Phase       string
}

// A swept group can still require an acknowledged find to clear its hold.
// A fire-and-forget retry only resets the crash counter.
func (a Answer) NeedsFind() bool { return a.Cleanup || a.CleanupHold || a.Mailbox }

// 登记只用来选收件人。每次询问都有新名字，收到答复还要核实父子身份没换。
func (r RunRecord) Ask() Answer {
	return r.ask(probeWait())
}

func (r RunRecord) ask(wait time.Duration) Answer {
	j, ok := r.child()
	if !ok {
		if !r.Alive() || !r.Gen.Valid() {
			return Answer{Phase: "等待裁判启动或重启"}
		}
		var path string
		if Protect(func() { path = task.Post("in/probe/", task.Message{Op: "probe", RunGen: r.Gen}) }) != nil {
			return Answer{Phase: "等待裁判启动或重启"}
		}
		reply := task.ReplyPath(path)
		defer task.Unlink(reply)
		defer task.Unlink(path)
		for end := time.Now().Add(min(wait, 300*time.Millisecond)); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			var a Answer
			if task.Read(reply, &a) && r.Gen.Matches(a.RunGen) {
				return a
			}
			// A running child no longer leaves the parent free to answer.
			// End only this wait: the caller must read the registration
			// again and obtain a fresh answer from the actual judge.
			var child Judge
			if task.ReadJSON(task.Dir+"judge.json", &child) == nil && child.Parent == r.Record &&
				r.Gen.Matches(child.RunGen) && child.Gen.Valid() && child.Alive() {
				break
			}
		}
		return Answer{Phase: "等待裁判启动或重启"}
	}
	var path string
	task.Check(Protect(func() {
		path = task.Post("in/probe/", task.Message{Op: "probe", JudgeGen: j.Gen})
	}))
	reply := task.ReplyPath(path)
	defer task.Unlink(reply)
	defer task.Unlink(path)
	for end := time.Now().Add(wait); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		var a Answer
		if !task.Read(reply, &a) {
			continue
		}
		if current, ok := r.child(); !ok || !j.Gen.Matches(a.JudgeGen) || current.Record != j.Record || Registration() != r {
			return Answer{Phase: "裁判已换代或退出"}
		}
		if !r.Alive() {
			return Answer{JudgeGen: j.Gen, Phase: Closing}
		}
		return a
	}
	return Answer{Phase: j.Phase + "，未收到裁判答话"}
}

type responder struct {
	offer   chan chan Answer
	done    chan struct{}
	phase   atomic.Value
	closing atomic.Bool
	polled  bool // owned by the judge loop
}

// 旁听先于读规格启动，跟着主循环发布的阶段取期限，不并发读正在更新的配置。
type probeStage struct {
	name string
	wait time.Duration
}

func WatchParent() {
	unix.CloseOnExec(4)
	reader := os.NewFile(4, "父进程存活管道")
	gone := make(chan struct{})
	task.SetParentGone(gone)
	go func() {
		defer reader.Close()
		reader.Read(make([]byte, 1))
		task.Point("parent-gone")
		close(gone)
	}()
}

// 旁听者只报告进度。只有主循环在可收件处接过询问，才能给出就绪答复。
func (j *Judge) Listen() func() {
	s := &responder{offer: make(chan chan Answer), done: make(chan struct{})}
	j.probe = s
	gen := j.Gen
	s.phase.Store(probeStage{"启动裁判", probeWait()})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		t := time.NewTicker(probeScan)
		defer t.Stop()
		var previous []string
		clean := time.After(2 * s.phase.Load().(probeStage).wait)
		for {
			select {
			case <-s.done:
				return
			case <-clean:
				previous = sweepProbes(previous)
				clean = time.After(2 * s.phase.Load().(probeStage).wait)
			case <-t.C:
				s.respond(gen)
			}
		}
	}()
	return func() {
		close(s.done)
		<-stopped
	}
}

// 询问者可能在答复落盘前就退出。隔一个完整的等待期再删，既不看文件时间，
// 也不依赖上一代裁判留下的内存记录。答复的临时文件只有本协程会写。
func sweepProbes(previous []string) []string {
	for _, path := range previous {
		if r := task.FileOwner(path); r.PID != 0 {
			var live bool
			if Protect(func() { live = r.Alive() }) != nil || live {
				continue
			}
		}
		task.Unlink(path)
	}
	paths, _ := task.List("in/probe")
	dir := task.Dir + "out/probe/"
	entries, _ := task.ReadDir(dir)
	for _, entry := range entries {
		if !entry.IsDir() {
			paths = append(paths, dir+entry.Name())
		}
	}
	return paths
}

func (s *responder) respond(gen task.Generation) {
	paths, err := task.List("in/probe")
	if err != nil {
		return // 不能让询问目录的故障打断普通收件，询问方有自己的答复期限。
	}
	var batch []string
	for _, p := range paths {
		var m task.Message
		if task.ReadJSON(p, &m) != nil || m.Op != "probe" {
			continue
		}
		if m.RunGen != "" {
			continue
		}
		if !gen.Matches(m.JudgeGen) {
			task.Unlink(p)
			continue
		}
		batch = append(batch, p)
	}
	if len(batch) == 0 {
		return
	}
	// 同一批询问共用一次主循环确认，后来才投进来的必须重新问。
	a := s.answer()
	a.JudgeGen = gen
	for _, p := range batch {
		if _, err := task.Stat(p); err == nil {
			if task.Orphaned() || s.closing.Load() {
				a.Ready, a.Phase = false, Closing
			}
			Protect(func() { task.Reply(p, a) })
		}
	}
}

func (s *responder) answer() Answer {
	if task.Orphaned() || s.closing.Load() {
		return Answer{Phase: Closing}
	}
	result := make(chan Answer, 1)
	select {
	case <-s.done:
		return Answer{Phase: Closing}
	case s.offer <- result:
		return <-result
	case <-time.After(s.phase.Load().(probeStage).wait / 5):
		if name := task.WaitingFor(); name != "" {
			return Answer{Phase: "等待 " + name}
		}
		return Answer{Phase: s.phase.Load().(probeStage).name}
	}
}

func (j *Judge) Leaving() {
	if j.probe != nil {
		j.probe.closing.Store(true)
	}
}

// AnswerBeforePoll lets a pending find cross the gap between two probes
// before the first potentially slow Git scan. Only the live main loop can
// answer. No readiness information carries over to subsequent probes.
func (j *Judge) AnswerBeforePoll(a Answer, wait time.Duration) {
	if !j.probe.polled {
		j.probe.polled = true
		// Allow a retry, the inbox scan and one more cycle for scheduling.
		wait = max(wait, min(task.ReadyWait(), 2*(probeRetry+probeScan)))
	}
	j.Answer(a, wait)
}

func (j *Judge) Answer(a Answer, wait time.Duration) {
	select {
	case c := <-j.probe.offer:
		if task.Orphaned() || j.probe.closing.Load() {
			a = Answer{Phase: Closing}
		}
		c <- a
	case <-task.ParentGone():
	case <-time.After(wait):
	}
}

// 收尾的应答可以续交接期，但不能推迟孤儿的总期限。
type handover struct {
	next, end time.Time
	stop      bool
}

func newHandover() handover {
	now := time.Now()
	return handover{next: now, end: now.Add(task.RunWait())}
}

func (w *handover) waiting(r RunRecord) bool {
	now := time.Now()
	if now.Before(w.next) {
		return true
	}
	left, orphan := checkOrphan(r)
	if orphan && left == 0 {
		w.next = now.Add(20 * time.Millisecond)
		w.end = now.Add(task.RunWait())
		return true
	}
	if w.stop {
		if orphan {
			w.next = now.Add(min(200*time.Millisecond, left))
		}
		return orphan
	}
	if !now.Before(w.end) {
		return false
	}
	w.next = now.Add(min(task.RunWait()/5, w.end.Sub(now)))
	if a := r.ask(min(probeWait(), w.end.Sub(now))); a.JudgeGen != "" && a.Phase == Closing {
		w.end = time.Now().Add(task.RunWait())
		w.next = time.Now().Add(task.RunWait() / 5)
	}
	if orphan && w.next.After(now.Add(left)) {
		w.next = now.Add(left)
	}
	return time.Now().Before(w.end)
}

// 停机专用进程发现已有父进程时，把请求留给它处理。
func takeRun(wait bool) (*os.File, error) {
	path := task.Dir + "run.lock"
	spec := task.OptionalSpec()
	task.Config.MS.Run, task.Config.MS.Orphan = spec.MS.Run, spec.MS.Orphan
	w := newHandover()
	w.stop = !wait
	for {
		lock, err := Lock(path, w.next)
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			return lock, err
		}
		var again bool
		if issue := Protect(func() { again = w.waiting(Registration()) }); issue != nil {
			// 登记有误也不能放弃原本的交接时间。
			lock, err := Lock(path, w.end)
			if err != nil {
				return nil, fmt.Errorf("无法确认上一任裁判：%w", issue)
			}
			return lock, nil
		}
		if !again {
			return Lock(path, time.Time{})
		}
	}
}

// 这里只确认已经有人取得互斥权并登记。不能把它当成裁判可以办事的证明。
func WaitParent() bool {
	w := newHandover()
	for {
		r := Registration()
		if r.Alive() {
			return true
		}
		if !w.waiting(r) {
			return Registration().Alive()
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func RequireParent() {
	if !WaitParent() {
		// 重放后立刻停止的父子可能在两次轮询之间就退完了。
		if Registration().Exit == Stopped {
			task.Check(errors.New(Stopped))
		}
		task.Check(fmt.Errorf("开窗后等待 %s 仍未确认父进程报到，登记在 %srun.json", task.RunWait(), task.Dir))
	}
}

// 旧裁判可能还在改 host.json。等它交还现场后才能关格或换代。
func (r RunRecord) WaitExit() {
	w := newHandover()
	// 留下退出结论时父进程还持有锁，不能把这次更新当成交接完成。
	for current := Registration(); current.Gen == r.Gen && current.JudgeGen == r.JudgeGen; current = Registration() {
		waiting := w.waiting(r)
		child, alive := r.child()
		if !alive && !r.Alive() {
			return
		}
		if !waiting && Registration() == current {
			// This handover can expire before the outer wake deadline.
			why := fmt.Sprintf("旧父进程 %d 或裁判 %s 尚未退出，未确认仍在收尾", r.PID, r.JudgeGen)
			if alive && current.Matches(child) && child.Phase != "" {
				why += "（旧裁判最后停在：" + child.Phase + "）"
			}
			task.Check(errors.New(why))
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// 父进程可能在读登记和查存活之间写完退出结论，也可能已有新一代接手。
func (r RunRecord) NeedsRestart() bool {
	if r.Alive() || Registration() != r {
		return false
	}
	if r.Exit != "" {
		task.Check(errors.New(r.Exit))
	}
	return true
}

func exitReason(r RunRecord) string {
	var f Failure
	if task.Read(task.Dir+"failure.json", &f) && f.Recovered == 0 && f.Reason != "" {
		return f.String()
	}
	var s struct {
		Cleanup bool
		Problem string
	}
	if task.Read(task.Dir+"state.json", &s) && s.Cleanup && s.Problem != "" {
		return "找回未能收完进程：" + s.Problem
	}
	if r.StopFailed.At != 0 {
		return StopFailure(r.StopFailed.Phase, r.StopFailed.Reason)
	}
	return ""
}

// 自动叫醒先让投递者看原信是否已经办完。找回最多接手一次。
func WaitReady(restart func()) Answer {
	var why string
	var answered task.Generation
	start := time.Now()
	for time.Since(start) < task.ReadyWait() {
		if why := StopStatus(start.UnixMilli()); why != "" {
			task.Check(errors.New(why))
		}
		r := Registration()
		if r.NeedsRestart() {
			if restart == nil {
				if reason := exitReason(r); reason != "" {
					task.Check(errors.New(reason))
				}
				task.Check(errors.New("等待裁判就绪时父进程已退出"))
			}
			restart()
			restart = nil
			answered = ""
			why = "等待接手的裁判"
			continue
		}
		a := r.ask(min(probeWait(), task.ReadyWait()-time.Since(start)))
		if a.Ready {
			return a
		}
		// 最后一问可能只剩几毫秒，没等到不能抹掉这一代真正答过的进度。
		if a.JudgeGen != "" || !answered.Matches(r.JudgeGen) {
			why, answered = a.Phase, a.JudgeGen
		}
		var f Failure
		if task.Read(task.Dir+"failure.json", &f) && f.Held {
			task.Check(errors.New(f.String()))
		}
		time.Sleep(probeRetry)
	}
	task.Check(fmt.Errorf("等待 %s，裁判仍未就绪：%s", time.Since(start).Round(time.Millisecond), why))
	return Answer{}
}
