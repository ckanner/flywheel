package proc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/ckanner/flywheel/internal/task"
)

type stopNote struct {
	Phase  string `json:",omitempty"`
	Reason string
	At     int64
	Crash  bool `json:",omitempty"`
}

type RunRecord struct {
	StopFailed stopNote `json:",omitzero"`
	Held       stopNote `json:",omitzero"`
	Record
	Gen, JudgeGen task.Generation
	Since         int64
	Exit          string `json:",omitempty"`
	StopOnly      bool   `json:",omitempty"`
}

const Stopped = "任务已停止"

// 只有停止自己可以在状态不明时继续收尾。
func ReadStop() (bool, error) {
	return readStop(task.Dir)
}

func readStop(dir string) (bool, error) {
	var s struct {
		Gate         json.RawMessage
		StopComplete bool
	}
	path := filepath.Join(dir, "state.json")
	err := task.ReadJSON(path, &s)
	if os.IsNotExist(err) {
		var r RunRecord
		if err = task.ReadJSON(filepath.Join(dir, "run.json"), &r); os.IsNotExist(err) {
			return false, nil
		}
		return err == nil && r.Exit == Stopped, err
	}
	if err == nil && (len(s.Gate) == 0 || bytes.Equal(bytes.TrimSpace(s.Gate), []byte("null"))) {
		return false, fmt.Errorf("%s：缺少裁判状态", path)
	}
	return err == nil && s.StopComplete, err
}

func UnreadableStop(err error) string {
	if MailIO(err) {
		return fmt.Sprintf("不知道停没停妥：%v。请先修好权限或磁盘，再执行 %s", err, task.Ctl("find", task.ID, task.Home))
	}
	return fmt.Sprintf("不知道停没停妥：%v。确认后删掉这个文件，再执行 %s（会照流水重算）", err, task.Ctl("find", task.ID, task.Home))
}

func StopComplete() bool {
	done, err := ReadStop()
	if err != nil {
		task.Check(errors.New(UnreadableStop(err)))
	}
	return done
}

// 旧的停止失败不挡人修好后找回。先看原件，再看答复前已经落盘的结果。
func StopStatus(start int64) string {
	pending := task.PendingStop()
	if StopComplete() {
		return Stopped
	}
	var r RunRecord
	err := task.ReadJSON(task.Dir+"run.json", &r)
	if err == nil && r.StopFailed.At >= start {
		return StopFailure(r.StopFailed.Phase, r.StopFailed.Reason)
	}
	if pending && err == nil && r.Alive() && (r.StopOnly || r.StopFailed.At == 0) {
		return "任务正在停止"
	}
	return ""
}

func WaitStopped(end time.Time) error {
	return Protect(func() { task.Must(task.WaitForExit(end, Registration().Alive)) })
}

type Failure struct {
	Judge               Record
	Role, Phase, Reason string
	At, Recovered       int64
	Count, Total        int
	Progress            int `json:",omitempty"`
	Held                bool
	Retry               string
	Retries             map[string]bool `json:",omitempty"`
}

func (f Failure) seenRetry(name string) bool {
	return name == "" || name == f.Retry || f.Retries[name]
}

func (f *Failure) addRetry(name string) {
	if name == "" {
		return
	}
	if f.Retries == nil {
		f.Retries = map[string]bool{}
	}
	f.Retries[name] = true
	f.Retry = name
}

func (f Failure) String() string {
	if f.Count == 0 {
		return f.Phase + "失败：" + f.Reason
	}
	msg := fmt.Sprintf("%s 在%s时失败（第 %d 次）：%s", f.Role, f.Phase, f.Count, f.Reason)
	if f.Held {
		return msg + "，已暂停重启。修复后执行 " + task.Ctl("find", task.ID, task.Home)
	}
	return msg
}

type Judge struct {
	Record
	Parent           Record
	Gen, RunGen      task.Generation
	probe            *responder
	Phase, Reason    string
	Stops            []string `json:",omitempty"`
	Since, Recovered int64
	reported         time.Time
}

// 报错本身也可能写不进去。不能让它再把接管收件的父进程带走。
func Protect(fn func()) (err error) {
	defer func() {
		if e := recover(); e != nil {
			var ok bool
			if err, ok = e.(error); !ok {
				err = fmt.Errorf("%v", e)
			}
		}
	}()
	fn()
	return nil
}

func (j *Judge) Enter(phase string) {
	if j.probe != nil {
		j.probe.phase.Store(probeStage{phase, probeWait()})
	}
	now := time.Now()
	if phase == j.Phase && now.Sub(j.reported) < min(time.Second, task.Config.JudgeWait()/4) {
		return
	}
	j.Phase, j.Since, j.reported = phase, now.UnixMilli(), now
	task.Save(task.Dir+"judge.json", j)
}

func (j *Judge) Report() {
	if e := recover(); e != nil {
		j.Reason = fmt.Sprint(e)
		if err := Protect(func() { task.Save(task.Dir+"judge.json", j) }); err != nil {
			fmt.Fprintln(os.Stderr, j.Reason)
		}
		if f := os.NewFile(5, "reason"); f != nil {
			fmt.Fprintln(f, j.Reason)
			f.Close()
		}
		os.Exit(1)
	}
}

func (j *Judge) TakeInbox() *os.File {
	lock, err := Lock(task.Dir+"in.lock", time.Now().Add(time.Second))
	if errors.Is(err, context.Canceled) {
		return nil
	}
	task.Must(err)
	j.Enter("收件")
	return lock
}

func (j *Judge) Recover() {
	j.Recovered = task.Now()
	task.Save(task.Dir+"judge.json", j)
}

type supervisor struct {
	panel     bool
	reg       RunRecord
	lock      *os.File
	show      func(string)
	f         Failure
	logOffset int64
	stops     []string
	tried     []string
	child     Record
	stopHeld  bool
}

func (s *supervisor) save(file string, v any) error {
	err := Protect(func() { task.Save(task.Dir+file, v) })
	if err != nil {
		s.show(fmt.Sprintf("写 %s 失败：%v\n", file, err))
	}
	return err
}

func (s *supervisor) markTried() {
	for _, p := range s.stops {
		if !slices.Contains(s.tried, p) {
			s.tried = append(s.tried, p)
		}
	}
}

func (s *supervisor) held() bool {
	return s.f.Held || s.stopHeld || s.reg.Held.At != 0
}

func (s *supervisor) clearReg(clear func(*RunRecord)) {
	next := s.reg
	clear(&next)
	if next.Gen == "" {
		s.reg = next
		return
	}
	if err := Protect(func() { task.Save(task.Dir+"run.json", next) }); err != nil {
		s.show(fmt.Sprintf("写 run.json 失败：%v\n", err))
		return
	}
	s.reg = next
}

// 系统读不了看三眼、每眼隔一秒；内容坏了当场停。停住记在 run.json 的 Held，不碰 failure.json。
func (s *supervisor) readStop() (bool, bool) {
	done, err := ReadStop()
	if err == nil {
		if s.reg.Held.At != 0 && !s.reg.Held.Crash {
			s.clearReg(func(r *RunRecord) { r.Held = stopNote{} })
		}
		return done, true
	}
	s.holdStop(err)
	return false, false
}

func (s *supervisor) holdStop(err error) {
	s.hold(UnreadableStop(err))
}

func (s *supervisor) loadFailure() bool {
	var f Failure
	err := task.ReadJSON(task.Dir+"failure.json", &f)
	if err == nil || os.IsNotExist(err) {
		s.f = f
		return true
	}
	reason := fmt.Sprintf("读取故障记录失败：%v", err)
	if task.ReadIssue(err) {
		reason += "。请先修好权限或磁盘，再执行 "
	} else {
		reason += "。确认后挪走这个文件，再执行 "
	}
	s.hold(reason + task.Ctl("find", task.ID, task.Home))
	return false
}

func (s *supervisor) hold(reason string) {
	if s.reg.Gen == "" && !s.reg.StopOnly && !strings.Contains(reason, filepath.Clean(task.Dir+"run.json")) {
		Protect(func() { s.register(true) })
	}
	if s.reg.Held.At == 0 || (!s.reg.Held.Crash && s.reg.Held.Reason != reason) {
		s.reg.Held = stopNote{Reason: reason, At: task.Now()}
		if s.reg.Gen != "" {
			s.save("run.json", s.reg)
		}
	}
	s.show(reason + "\n")
}

func StopFailure(phase, reason string) string {
	return "停止未能确认，清理可能未完成：" + phase + "：" + reason
}

// 答复写不出去时原件还在。只有新投的停止能越过暂停、免计一次连败。
func (s *supervisor) newStop() bool {
	return slices.ContainsFunc(s.stops, func(p string) bool { return !slices.Contains(s.tried, p) })
}

// 旧的 failure.json 只记了最近那一条 Retry；换父进程时把旧流水里它之前的条目补进 Retries，不再清一遍。
func (s *supervisor) seedRetries() {
	if len(s.f.Retries) > 0 || s.f.Retry == "" {
		return
	}
	s.f.Retries = map[string]bool{s.f.Retry: true}
	b, err := os.ReadFile(task.Dir + "events.jsonl")
	if err != nil {
		return
	}
	n := bytes.LastIndexByte(b, '\n') + 1
	if n == 0 {
		return
	}
	var seen []string
	found := -1
	for line := range bytes.Lines(b[:n]) {
		var rec struct {
			Data struct{ Retry string }
		}
		if json.Unmarshal(line, &rec) == nil && rec.Data.Retry != "" {
			if rec.Data.Retry == s.f.Retry {
				found = len(seen)
			}
			seen = append(seen, rec.Data.Retry)
		}
	}
	limit := len(seen)
	if found >= 0 {
		limit = found + 1
	}
	for _, name := range seen[:limit] {
		s.f.Retries[name] = true
	}
}

// 进展和人按的找回/继续都原子地写进流水；只在崩后或站稳时增量扫一遍。
func (s *supervisor) syncFromLog() bool {
	changed := false
	// 平常的 find 只投不等；裁判还没读到就崩了，原件仍在收件夹里，崩的那一刻也要认这一次。
	if paths, err := task.List("in"); err == nil {
		for _, p := range paths {
			name := filepath.Base(p)
			if s.f.seenRetry(name) {
				continue
			}
			var m task.Message
			if task.ReadJSON(p, &m) == nil && m.Launch == 0 && m.Op == "find" && m.NoteOnly && len(m.Args) == 0 {
				s.f.addRetry(name)
				s.f.Count = 0
				changed = true
			}
		}
	}
	f, err := os.Open(task.Dir + "events.jsonl")
	if err != nil {
		return changed
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return changed
	}
	if info.Size() < s.logOffset {
		s.logOffset = 0
	}
	if info.Size() == s.logOffset {
		return changed
	}
	if _, err := f.Seek(s.logOffset, io.SeekStart); err != nil {
		return changed
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return changed
	}
	n := bytes.LastIndexByte(b, '\n') + 1
	if n == 0 {
		return changed
	}
	s.logOffset += int64(n)
	maxProgress := s.f.Progress
	var retries []string
	for line := range bytes.Lines(b[:n]) {
		var rec struct {
			Data struct {
				Progress int
				Retry    string
			}
		}
		if json.Unmarshal(line, &rec) != nil {
			continue
		}
		if rec.Data.Progress > maxProgress {
			maxProgress = rec.Data.Progress
		}
		if rec.Data.Retry != "" {
			retries = append(retries, rec.Data.Retry)
		}
	}
	if maxProgress > s.f.Progress {
		s.f.Progress = maxProgress
		s.f.Count = 0
		changed = true
	}
	for _, name := range retries {
		if !s.f.seenRetry(name) {
			s.f.addRetry(name)
			s.f.Count = 0
			changed = true
		}
	}
	return changed
}

func (s *supervisor) fail(role, phase string, err error) {
	if len(s.stops) == 0 {
		s.syncFromLog()
		f := &s.f
		f.Count++
		f.Total++
		f.Held = f.Count >= 3
		f.Role, f.Judge, f.Phase, f.Reason = role, s.child, phase, err.Error()
		f.At, f.Recovered = task.Now(), 0
		saveErr := s.save("failure.json", s.f)
		if f.Held && saveErr != nil {
			s.reg.Held = stopNote{
				Phase:  phase,
				Reason: fmt.Sprintf("%s，failure.json 写不进去：%v", f.String(), saveErr),
				At:     f.At,
				Crash:  true,
			}
			if s.reg.Gen != "" {
				s.save("run.json", s.reg)
			}
		} else if f.Held && s.reg.Held.Crash {
			s.clearReg(func(r *RunRecord) { r.Held = stopNote{} })
		}
		s.show(f.String() + "\n")
		return
	}
	s.reg.StopFailed = stopNote{Phase: phase, Reason: err.Error(), At: task.Now()}
	if s.reg.Gen != "" {
		s.save("run.json", s.reg)
	}
	// 只在裁判退出、这次的原因落盘后才答。一个坏答复不能挡住同批其他人。
	s.replyStops(StopFailure(phase, err.Error()))
}

func (s *supervisor) replyStops(reply string) {
	for _, p := range task.PendingStops(s.stops) {
		if err := Protect(func() { task.Reply(p, reply) }); err != nil {
			s.show(err.Error() + "\n")
		}
	}
	s.show(reply + "\n")
}

func (s *supervisor) read(path string, v any) bool {
	err := task.ReadJSON(path, v)
	if err != nil && !os.IsNotExist(err) {
		s.show(err.Error() + "\n")
	}
	return err == nil
}

// 只看任务目录，不碰工作树，也不替裁判判普通请求。写完答复后断线只补删原件。
func (s *supervisor) requests() (start bool) {
	paths, err := task.List("in")
	if err != nil {
		s.show(err.Error() + "\n")
	}
	// 先圈定这一次能答的全部停止。不能让同一批的找回先清掉连败次数。
	s.stops = task.PendingStops(paths)
	if len(s.stops) == 0 {
		s.stopHeld = false
	}
	if start = s.newStop(); start || s.reg.StopOnly || !s.held() {
		return start
	}
	err = Protect(func() {
		for _, p := range paths {
			var m task.Message
			if !s.read(p, &m) || m.Launch != 0 || !slices.Contains([]string{"stop", "resume", "find"}, m.Op) {
				continue
			}
			if s.stopHeld && slices.Contains(s.tried, p) {
				continue
			}
			name := filepath.Base(p)
			if replied, err := task.Replied(p); err != nil {
				s.show(err.Error() + "\n")
				continue
			} else if replied {
				continue
			}
			if len(m.Args) != 0 {
				task.Reply(p, "未收下，"+m.Op+" 不接受额外参数")
				continue
			}
			switch {
			case m.Op == "stop":
				continue
			case s.stopHeld:
				s.tried = append(s.tried, p)
				start = true
				return
			case s.reg.Held.At != 0 && !s.reg.Held.Crash:
				if done, ok := s.readStop(); !ok {
					task.Reply(p, s.reg.Held.Reason)
				} else if done {
					task.Reply(p, Stopped)
					s.clearReg(func(r *RunRecord) { r.Held, r.StopFailed, r.Exit = stopNote{}, stopNote{}, Stopped })
					start = true
				} else if !s.loadFailure() {
					task.Reply(p, s.reg.Held.Reason)
				} else {
					start = !s.f.Held
				}
				return
			case s.reg.Held.Crash:
				if !s.f.seenRetry(name) {
					s.f.addRetry(name)
					s.f.Held, s.f.Count = false, 0
					s.save("failure.json", s.f)
					s.clearReg(func(r *RunRecord) { r.Held = stopNote{} })
					start = true
					return
				}
				if m.Op == "resume" {
					task.Reply(p, "继续未能确认："+s.reg.Held.Reason)
				} else {
					task.Reply(p, "找回失败："+s.reg.Held.Reason)
				}
			case !s.f.seenRetry(name):
				var saved Failure
				if err := task.ReadJSON(task.Dir+"failure.json", &saved); err != nil && !os.IsNotExist(err) {
					task.Reply(p, "无法重试："+err.Error())
					continue
				}
				s.f.addRetry(name)
				s.f.Held, s.f.Count = false, 0
				s.save("failure.json", s.f)
				start = true
				return
			case m.Op == "resume":
				task.Reply(p, "继续未能确认："+s.f.String())
			default:
				task.Reply(p, "找回失败："+s.f.String())
			}
		}
	})
	if err != nil {
		s.show(fmt.Sprintf("处理故障期间的请求：%v\n", err))
	}
	return start
}

func (s *supervisor) answerProbes() {
	paths, err := task.List("in/probe")
	if err != nil {
		return
	}
	bestAt := int64(-1)
	var reason string
	pick := func(at int64, line string) {
		if at > bestAt {
			bestAt, reason = at, line
		}
	}
	if s.reg.StopFailed.At != 0 {
		pick(s.reg.StopFailed.At, StopFailure(s.reg.StopFailed.Phase, s.reg.StopFailed.Reason))
	}
	if s.reg.Held.At != 0 {
		pick(s.reg.Held.At, s.reg.Held.Reason)
	}
	if s.f.At != 0 && s.f.Recovered == 0 {
		pick(s.f.At, s.f.String())
	}
	for _, p := range paths {
		var m task.Message
		if task.ReadJSON(p, &m) != nil || m.Op != "probe" || !s.reg.Gen.Matches(m.RunGen) {
			continue
		}
		if _, err := task.Stat(p); err == nil {
			Protect(func() {
				task.Reply(p, Answer{RunGen: s.reg.Gen, Held: s.held(), Phase: reason})
			})
		}
	}
}

func supervise(lock *os.File, stopOnly bool, screen Screen) {
	s := supervisor{lock: lock}
	s.reg.StopOnly = stopOnly
	switch {
	case stopOnly: // 标准错误是 run.out，退出前写完答复失败的原因。
		s.show = func(text string) { fmt.Fprint(os.Stderr, text) }
	case screen != nil:
		show, closeScreen := screen()
		defer closeScreen()
		s.panel, s.show = true, show
	default:
		s.show = Display(os.Stderr)
	}
	if !stopOnly {
		s.loadFailure()
	} else {
		_ = task.ReadJSON(task.Dir+"failure.json", &s.f)
	}
	if !stopOnly {
		var old RunRecord
		if task.ReadJSON(task.Dir+"run.json", &old) == nil && old.Held.At != 0 && old.Held.Crash {
			s.reg.Held = old.Held
		}
	}
	s.seedRetries()
	if s.held() && !stopOnly {
		if err := Protect(func() { s.register(true) }); err != nil {
			s.show(err.Error() + "\n")
		}
	}
	var nextReg time.Time
	for task.Current() {
		if s.f.Held && !stopOnly {
			s.show(s.f.String() + "\n")
		}
		for !s.requests() && (stopOnly || s.held()) {
			if stopOnly || !task.Current() {
				return
			}
			if s.reg.Gen == "" && !time.Now().Before(nextReg) {
				_ = Protect(func() { s.register(true) })
				nextReg = time.Now().Add(250 * time.Millisecond)
			}
			s.answerProbes()
			time.Sleep(50 * time.Millisecond)
		}
		if s.run() || !task.Current() {
			return
		}
		if len(s.stops) > 0 {
			s.markTried()
			s.stopHeld = true
		}
		if s.stopHeld || s.reg.Held.At != 0 || !s.f.Held && s.requests() {
			continue
		}
		if err := Protect(func() {
			jobs, seats := Sweep(time.Now().Add(ExitWait))
			task.Must(errors.Join(jobs, seats))
		}); err != nil && err.Error() != s.f.Reason {
			s.f.Reason += fmt.Sprintf("，重启前清理失败：%v", err)
			s.save("failure.json", s.f)
			s.show(s.f.String() + "\n")
		}
		end := time.Now().Add(time.Duration(s.f.Count) * time.Second)
		for !s.f.Held && time.Now().Before(end) {
			if s.requests() {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
}

func (s *supervisor) register(keepHeld bool) {
	if s.reg.Gen == "" {
		s.reg.Gen.Next(nil, func(gen task.Generation) {
			var old RunRecord
			task.ReadJSON(task.Dir+"run.json", &old)
			var held stopNote
			if keepHeld {
				held = s.reg.Held
				if held.At == 0 && old.Held.At != 0 && old.Held.Crash {
					held = old.Held
				}
			}
			reg := RunRecord{Record: Self(), Gen: gen, Since: task.Now(), StopOnly: s.reg.StopOnly, StopFailed: old.StopFailed, Held: held}
			task.Save(task.Dir+"run.json", reg)
			s.reg = reg
		})
	}
}

func (s *supervisor) run() bool {
	if len(s.stops) == 0 {
		if done, ok := s.readStop(); !ok {
			return false
		} else if done {
			return true
		}
	}
	var cmd *exec.Cmd
	var writer, reportR *os.File
	phase := "登记父进程"
	s.child = Record{}
	if err := Protect(func() {
		s.register(len(s.stops) > 0)
		// 上一位已经 Wait 完才到这里。先撤掉它的登记，再发布下一位的代号。
		s.reg.JudgeGen.Next(func() {
			task.Remove(task.Dir + "judge.json")
		}, func(gen task.Generation) {
			s.reg.JudgeGen, s.reg.Since = gen, task.Now()
			task.Save(task.Dir+"run.json", s.reg)
		})
		phase = "启动裁判"
		reader, w, err := os.Pipe()
		task.Must(err)
		defer reader.Close()
		writer = w
		rr, rw, err := os.Pipe()
		task.Must(err)
		defer rw.Close()
		reportR = rr
		cmd = exec.Command(task.Self, "judge", task.ID, task.Num(os.Getpid()), string(s.reg.JudgeGen), string(s.reg.Gen))
		cmd.ExtraFiles = []*os.File{s.lock, reader, rw}
		// 终端挂断由父进程处理，裁判从管道得知后还要收尾。
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Stderr = os.Stderr
		if !s.panel {
			cmd.Stdout = os.Stdout
		}
		task.Point("judge")
		if !task.Current() {
			task.Check(fmt.Errorf("任务目录已换：%s", task.Dir))
		}
		task.Must(cmd.Start())
	}); err != nil {
		if writer != nil {
			writer.Close()
		}
		if reportR != nil {
			reportR.Close()
		}
		if !task.Current() {
			return true
		}
		s.fail("run", phase, err)
		return false
	}
	defer writer.Close()
	report := make(chan string, 1)
	go func() {
		defer reportR.Close()
		b, _ := io.ReadAll(io.LimitReader(reportR, 64<<10))
		lines := strings.Split(strings.TrimSpace(string(b)), "\n")
		for i := len(lines) - 1; i >= 0; i-- {
			if line := strings.TrimSpace(lines[i]); line != "" {
				report <- line
				return
			}
		}
		report <- ""
	}()
	if err := Protect(func() { s.child = Lookup(cmd.Process.Pid) }); err != nil {
		s.show(fmt.Sprintf("无法核对裁判 %d：%v\n", cmd.Process.Pid, err))
	}
	return s.wait(cmd, report)
}

func (s *supervisor) wait(cmd *exec.Cmd, report <-chan string) bool {
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	limit := task.OptionalSpec().JudgeWait()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	stage := Judge{Phase: "启动裁判", Since: task.Now()}
	// 登记时间只用来认进展。由父进程用单调时钟计时，合盖休眠不算卡住。
	progress := time.Now()
	for {
		var err error
		exited := false
		select {
		case err = <-done:
			exited = true
		case <-ticker.C:
		}
		if !task.Current() {
			return true
		}
		var j Judge
		readErr := task.ReadJSON(task.Dir+"judge.json", &j)
		if readErr == nil && s.reg.Matches(j) && j.PID == cmd.Process.Pid && j.Since > 0 &&
			(s.child.Born == 0 || s.child.Born == j.Born) {
			if j.Phase != stage.Phase || j.Since != stage.Since {
				progress = time.Now()
			}
			stage, s.child = j, j.Record
			if j.Recovered != 0 && len(s.stops) == 0 && len(j.Stops) == 0 {
				if s.reg.StopFailed.At != 0 {
					s.clearReg(func(r *RunRecord) { r.StopFailed = stopNote{} })
				}
				if !s.f.Held && s.f.At != 0 && s.f.Recovered == 0 {
					s.syncFromLog()
					s.f.Recovered = j.Recovered
					s.save("failure.json", s.f)
				}
			}
		}
		phase := "运行裁判"
		if !exited {
			elapsed := time.Since(progress)
			if elapsed < limit {
				continue
			}
			// 只有 Wait 证实子进程已退，父进程才能重启或代答。
			if err := Protect(func() {
				if s.child.Born == 0 {
					panic(fmt.Sprintf("无法核对裁判 %d 的出生时间", cmd.Process.Pid))
				}
				task.Must(s.child.Kill(false, time.Now().Add(ExitWait)))
			}); err != nil {
				s.show(fmt.Sprintf("裁判在%s超时，未能收回：%v\n", stage.Phase, err))
				continue
			}
			<-done
			phase, err = stage.Phase, fmt.Errorf("裁判 %d 已 %s 没有进展，已收回", cmd.Process.Pid, elapsed.Round(time.Millisecond))
		}
		// 写完停妥的事实后即使没来得及正常退，也不能再起一轮。
		stopped, stopOK := stage.Phase == Stopped, stage.Phase == Stopped
		if !stopped {
			stopped, stopOK = s.readStop()
		}
		if stopped || stopOK && err == nil && stage.Reason == "" {
			// 仍持有 run.lock。只有 Wait 确认正常退出，才给这一代留下结论。
			var current RunRecord
			if s.read(task.Dir+"run.json", &current) && current == s.reg {
				current.Exit = "父进程已正常退出"
				if stopped {
					current.Exit, current.StopFailed, current.Held = Stopped, stopNote{}, stopNote{}
				}
				s.save("run.json", current)
			}
			return true
		}
		// 裁判接管收件时还可能有后来投到的停止。
		cleanup := err == nil
		for _, p := range stage.Stops {
			if filepath.Dir(p) == task.Dir+"in" && !slices.Contains(s.stops, p) {
				s.stops = append(s.stops, p)
			}
		}
		if !stopOK {
			if len(s.stops) > 0 {
				s.replyStops(s.reg.Held.Reason)
			}
			return false
		}
		if stage.Reason != "" {
			phase, err = stage.Phase, errors.New(stage.Reason)
		} else if reported := <-report; reported != "" {
			err = errors.New(reported)
		} else if readErr != nil && !os.IsNotExist(readErr) {
			err = errors.Join(err, readErr)
		}
		s.fail("judge", phase, err)
		return cleanup && !s.f.Held
	}
}
