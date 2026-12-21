package hook

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

func Pending(s *task.State) bool {
	l := s.Gate.Letter
	return l != nil && l.State == "knocked" && l.Launch == s.Gate.Launch
}
func Note(l *gate.Letter) string {
	return fmt.Sprintf("[飞轮 %s-%d-k%x] 有信，看 .fw/inbox/%d.md，照现在写的做", task.ID, l.ID, l.Knock, l.ID)
}
func Mail(s *task.State, l *gate.Letter) {
	if l == nil {
		return
	}
	status := "有效"
	if l.State == "void" {
		status = "作废"
	} else if l.State == "done" {
		status = "已办"
	} else if s.Mail[l.ID] != "" {
		return
	}
	text := fmt.Sprintf("# 第 %d 封信\n状态：%s\n约定：第 %d 版\n", l.ID, status, l.Key.Contract)
	if status == "有效" {
		text += "\n要办的：\n"
		multiline := false
		for _, i := range l.Items {
			desc := s.Texts[i.Kind+" "+i.ID]
			if i.Kind == "start" {
				desc = "按约定完成 " + task.Config.Name
			}
			if i.Kind == "fix" || i.Kind == "ruled" {
				id, detail, check := strings.Cut(i.ID, "\x00")
				i.ID = id
				if check {
					// 同一检查前后可能报不同的错，信上要用这一回的原话。
					desc = detail
				} else {
					desc = s.Texts["review "+id]
				}
			}
			if i.Kind == "ruled" {
				desc += "（用户定了听评审的，不能再申诉）"
			}
			multiline = multiline || strings.Contains(desc, "\n")
			text += fmt.Sprintf("- %s %s：%s\n", i.Kind, i.ID, strings.ReplaceAll(desc, "\n", "\n  "))
		}
		if multiline {
			text += "\n多行说明从第二行起，行首加了两个空格用于对齐，其余一字未改。\n"
		}
		text += fmt.Sprintf("\n办完以后写 .fw/done/%[1]d.json：{\"letter\": %[1]d, \"how\": \"changed 或 explained\", \"note\": \"一句话\"}。\n.fw/done/%[1]d.json 已经在了，就是办过了，什么都不用做。\n", l.ID)
	}
	s.Mail[l.ID] = text
}
func Flush(s *task.State) error {
	for id, text := range s.Mail {
		path := task.Config.Tree + "/.fw/inbox/" + task.Num(id) + ".md"
		b, err := task.ReadFile(path, 32<<20)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if string(b) != text {
			task.Put(path, []byte(text), 0600)
		}
	}
	return nil
}

// 投递时还拿着锁的裁判可能正在退出，等回话期间也要复查。
func Wake() bool {
	return proc.Running() || host.Load(false).Wake(false)
}
func Post(m task.Message) string {
	name := task.Token() + ".json"
	task.Save(task.Dir+"in/"+name, m)
	if m.Launch != 0 {
		return task.Dir + "in/" + name
	}
	return task.Dir + "out/" + name
}

type waiter struct {
	proc.Record
	Client int
}

func Hook(kind string) {
	var m task.Message
	task.Must(json.NewDecoder(os.Stdin).Decode(&m))
	m.PID, _ = strconv.Atoi(os.Getenv("FW_PID"))
	m.Launch, _ = strconv.Atoi(os.Getenv("FW_LAUNCH"))
	m.Op = kind
	if m.Turn == "" {
		m.Turn = m.PromptID
	}
	if os.Getenv("FW_SEAT") == "plan" {
		if kind != "session" && kind != "start" {
			return
		}
		m.Op = "plan"
	}
	if kind == "wait" {
		lock := proc.MustLock(task.Dir+"wait.lock", time.Now().Add(time.Second))
		var r proc.Record
		if !r.Read(Path("dev", m.Launch)) || r.PID != m.PID || !r.Alive() {
			lock.Close()
			return
		}
		p := task.Dir + "wait/" + task.Token() + ".json"
		task.Save(p, waiter{proc.Self(), m.PID})
		latestWaiter(r)
		lock.Close()
		defer task.Remove(p)
		for end := time.Now().Add(7 * 24 * time.Hour); time.Now().Before(end) && r.Alive(); time.Sleep(50 * time.Millisecond) {
			if b, e := task.ReadFile(p+".wake", 1<<20); e == nil {
				task.Point("knock")
				fmt.Fprintln(os.Stderr, string(b))
				task.Remove(p)
				task.Remove(p + ".wake")
				os.Exit(2)
			} else if !os.IsNotExist(e) {
				task.Check(e)
			}
			if _, e := os.Stat(p); os.IsNotExist(e) {
				return
			} else {
				task.Check(e)
			}
		}
		return
	}
	r := proc.Self()
	m.HookPID, m.HookBorn = r.PID, r.Born
	path := Post(m)
	for end := task.Now() + int64(task.Config.MS.Hook); task.Now() < end; time.Sleep(15 * time.Millisecond) {
		if _, e := os.Stat(path); os.IsNotExist(e) {
			return
		} else {
			task.Check(e)
		}
		var awake bool
		if err := task.Try(func() { awake = Wake() }); err != nil {
			task.Save(task.Dir+"wake-error.json", map[string]any{"At": task.Now(), "Reason": err.Error()})
			task.Check(err)
		}
		if !awake {
			return
		}
	}
}
func Send(s *task.State, r proc.Record) (bool, error) {
	if task.Config.Dev.Door != "codex" {
		return Knock(s, r)
	}
	msg := Note(s.Gate.Letter)
	if s.Thread == "" {
		return false, nil
	}
	args := task.Config.Dev.Command
	out := task.Dir + "queue/" + task.Token()
	task.Mk(out)
	cmd := append(args, "queue", "--thread", s.Thread, "--message", msg)
	vars := append(env("dev", s.Gate.Launch), "FW_OUT="+out)
	task.Point("knock")
	job := proc.Start("queue", cmd, task.Config.Tree, out, vars)
	for end := task.Now() + int64(task.Config.MS.Hook); !job.Done() && task.Now() < end; {
		time.Sleep(10 * time.Millisecond)
	}
	err := job.Stop(time.Now().Add(proc.ExitWait))
	_, stat := os.Stat(out + "/ok")
	if stat != nil && !os.IsNotExist(stat) {
		return false, errors.Join(err, stat)
	}
	return stat == nil, err
}
func Knock(s *task.State, r proc.Record) (bool, error) {
	msg := Note(s.Gate.Letter)
	lock, err := proc.Lock(task.Dir+"wait.lock", time.Now().Add(time.Second))
	if err != nil {
		return false, err
	}
	defer lock.Close()
	newest := latestWaiter(r)
	if newest == "" {
		return false, nil
	}
	task.Point("knock")
	task.Put(newest+".wake", []byte(msg), 0600)
	return true, nil
}

func latestWaiter(r proc.Record) string {
	newest := ""
	for _, path := range task.Files("wait") {
		var w waiter
		if !task.Read(path, &w) {
			continue
		}
		if w.PID <= 1 || w.Born <= 0 || w.Client <= 1 {
			task.Check(fmt.Errorf("%s：等待钩子登记不全", path))
		}
		if w.Client == r.PID && w.Alive() {
			if _, e := os.Stat(path + ".wake"); e == nil {
				continue
			} else if !os.IsNotExist(e) {
				task.Check(e)
			}
			if newest != "" {
				task.Remove(newest)
			}
			newest = path
		} else {
			if _, err := os.Stat(path + ".wake"); err == nil {
				task.Remove(path + ".wake")
			} else if !os.IsNotExist(err) {
				task.Check(err)
			}
			task.Remove(path)
		}
	}
	return newest
}
