package hook

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/ckanner/flywheel/internal/gate"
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

func Post(m task.Message) string {
	path := task.Post("in/", m)
	if m.Launch != 0 {
		return path
	}
	return task.ReplyPath(path)
}

type waiter struct {
	proc.Record
	Client int
}

func (w waiter) matches(r proc.Record) bool {
	return w.Client == r.PID && r.SeatGen.Matches(w.SeatGen) && w.Alive()
}

func currentClient(r proc.Record, launch int) bool {
	return r.SeatGen.Valid() && proc.ClientAt("dev", launch).Record == r && r.Alive()
}

func Hook(kind string) {
	var m task.Message
	task.Must(json.NewDecoder(os.Stdin).Decode(&m))
	m.SeatGen = task.Generation(os.Getenv("FW_SEAT_GEN"))
	m.PID, _ = strconv.Atoi(os.Getenv("FW_PID"))
	m.Launch, _ = strconv.Atoi(os.Getenv("FW_LAUNCH"))
	m.Op = kind
	if m.Turn == "" {
		m.Turn = m.PromptID
	}
	role := os.Getenv("FW_SEAT")
	if (role != "dev" && role != "plan") || m.Launch < 1 {
		return
	}
	client := proc.ClientAt(role, m.Launch).Record
	if client.PID != m.PID || !client.SeatGen.Matches(m.SeatGen) || !client.Alive() {
		return
	}
	if role == "plan" {
		if kind != "session" && kind != "start" {
			return
		}
		m.Op = "plan"
	}
	if kind == "wait" {
		lock := proc.MustLock(task.Dir+"wait.lock", time.Now().Add(time.Second))
		if !currentClient(client, m.Launch) {
			lock.Close()
			return
		}
		p := task.Dir + "wait/" + task.Token() + ".json"
		self := proc.Self()
		self.SeatGen = m.SeatGen
		w := waiter{self, m.PID}
		// 持锁新登记的排在最后，不能让文件名里的墙钟决定先后。
		old := latestWaiter(client)
		task.Save(p, w)
		if old != "" {
			task.Remove(old)
		}
		lock.Close()
		defer task.Remove(p)
		for end := time.Now().Add(7 * 24 * time.Hour); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			if b, e := task.ReadFile(p+".wake", 1<<20); e == nil {
				var saved waiter
				if !task.Read(p, &saved) || saved != w || !currentClient(client, m.Launch) {
					task.Remove(p + ".wake")
					return
				}
				task.Point("knock")
				fmt.Fprintln(os.Stderr, string(b))
				task.Remove(p)
				task.Remove(p + ".wake")
				os.Exit(2)
			} else if !os.IsNotExist(e) {
				task.Check(e)
			}
			if !currentClient(client, m.Launch) {
				return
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
	var delivery Delivery
	for end := time.Now().Add(task.HookWait()); ; time.Sleep(15 * time.Millisecond) {
		if _, e := os.Stat(path); os.IsNotExist(e) {
			return
		} else {
			task.Check(e)
		}
		if !time.Now().Before(end) {
			task.Check(delivery.last)
			return
		}
		if waiting, _ := delivery.Check(); waiting != "" {
			return
		}
	}
}
func QueueKey(s *task.State, r proc.Record) []string {
	l := s.Gate.Letter
	return []string{task.Num(l.ID), task.Num(l.Knock), task.Num(l.Launch), task.Num(r.PID), strconv.FormatInt(r.Born, 10), string(r.SeatGen), s.Thread}
}

func Queue(s *task.State, r proc.Record) *proc.JobRun {
	out := task.Dir + "queue/" + task.Token()
	task.Mk(out)
	cmd := append(task.Config.Dev.Command, "queue", "--thread", s.Thread, "--message", Note(s.Gate.Letter))
	vars := append(env("dev", s.Gate.Launch), "FW_OUT="+out)
	task.Point("knock")
	return proc.Start("queue", cmd, task.Config.Tree, out, vars, QueueKey(s, r)...)
}

func Knock(s *task.State, r proc.Record) (bool, error) {
	msg := Note(s.Gate.Letter)
	lock, err := proc.Lock(task.Dir+"wait.lock", time.Now().Add(time.Second))
	if err != nil {
		return false, err
	}
	defer lock.Close()
	if !currentClient(r, s.Gate.Launch) {
		return false, nil
	}
	newest := latestWaiter(r)
	var w waiter
	if newest == "" || !task.Read(newest, &w) || !w.matches(r) || !currentClient(r, s.Gate.Launch) {
		return false, nil
	}
	task.Point("knock")
	task.Put(newest+".wake", []byte(msg), 0600)
	return true, nil
}

func latestWaiter(r proc.Record) string {
	newest := ""
	paths, err := task.List("wait")
	task.Check(err)
	for _, path := range paths {
		var w waiter
		if !task.Read(path, &w) {
			continue
		}
		if w.PID <= 1 || w.Born <= 0 || w.Client <= 1 || !w.SeatGen.Valid() {
			task.Check(fmt.Errorf("%s：等待钩子登记不全", path))
		}
		if w.matches(r) {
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
