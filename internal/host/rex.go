package host

import (
	"encoding/json"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
	"os"
	"os/exec"
	"syscall"
	"time"
)

type Host struct {
	Home, Server, Mode, Rex, Session string
	Blocks                           map[string]string
}

func Load(open bool) *Host {
	h := &Host{Home: task.Home, Server: os.Getenv("REX_SERVER"), Mode: os.Getenv("FW_HOST"), Rex: os.Getenv("FW_REX"), Blocks: map[string]string{}}
	if open {
		if h.Mode == "" {
			h.Mode = "rex"
		}
		if h.Mode != "none" && h.Server == "" {
			panic("请设置 REX_SERVER")
		}
		if h.Rex == "" {
			h.Rex, _ = exec.LookPath("rex")
			if h.Rex == "" {
				h.Rex = "/Applications/Rex.app/Contents/Helpers/Rex Server.rex/Contents/MacOS/rex"
			}
		}
		h.Save()
	} else {
		var saved Host
		if !task.Read(task.Dir+"host.json", &saved) || saved.Home != h.Home || h.Mode != "" && h.Mode != saved.Mode || h.Server != "" && h.Server != saved.Server {
			panic("任务不存在或服务不匹配")
		}
		h = &saved
	}
	return h
}

// Claim 只由拿到 run.lock 的裁判调用。等开窗的 ctl 写完再读，
// 从此到裁判退出，Wake 看到 run.lock 就不会再改登记。
func Claim() *Host {
	defer proc.Lock(task.Dir+"host.lock", true).Close()
	h := Load(false)
	block := os.Getenv("REX_BLOCK")
	if h.Mode == "none" || block == "" || h.Session != "" && h.Blocks["run"] == block {
		return h
	}
	h.Blocks["run"] = block
	// 开窗命令可能没来得及保存返回值，也可能从别的会话启动了裁判。
	if h.Session == "" || !h.Visible()[block] {
		candidate := *h
		var list struct{ Sessions []map[string]any }
		if !h.rex(&list, "ls", "--json") {
			h.rex(&list.Sessions, "ls", "--json")
		}
		for _, session := range list.Sessions {
			candidate.Session, _ = session["session_id"].(string)
			if candidate.Session != "" && candidate.Visible()[block] {
				h.Session = candidate.Session
				break
			}
		}
		if h.Session == "" {
			panic("暂时找不到飞轮所在的会话")
		}
	}
	h.Save()
	return h
}
func (h *Host) Save() { task.Save(task.Dir+"host.json", h) }
func (h *Host) rex(v any, args ...string) bool {
	if h.Server == "" {
		panic("REX_SERVER 未设置")
	}
	c := exec.Command(h.Rex, append([]string{"--autostart=false"}, args...)...)
	c.Env = append(os.Environ(), "REX_SERVER="+h.Server)
	task.Point("rex-" + args[0])
	b, e := c.Output()
	return e == nil && (v == nil || json.Unmarshal(b, v) == nil)
}
func (h *Host) Visible() map[string]bool {
	live := map[string]bool{}
	if h.Mode == "none" {
		return live
	}
	var list struct {
		Blocks []struct {
			ID string `json:"block_id"`
		}
	}
	if !h.rex(&list, "block", "ls", "-s", h.Session, "--json") {
		return nil
	}
	for _, b := range list.Blocks {
		live[b.ID] = true
	}
	return live
}
func (h *Host) Close(role string) {
	if id := h.Blocks[role]; id != "" {
		delete(h.Blocks, role)
		h.Save()
		h.rex(nil, "block", "close", id)
	}
}
func (h *Host) Open(role string, n int) {
	args := []string{"run", task.ID}
	if role != "run" {
		args = []string{"seat", task.ID, role, task.Num(n)}
	}
	if h.Mode == "none" {
		c := exec.Command(task.Self, args...)
		c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		c.Env = append(os.Environ(), "FW_HOME="+h.Home, "FW_HOST=none")
		task.Point(role)
		task.Must(c.Start())
		go c.Wait()
		return
	}
	var cmd []string
	switch {
	case h.Session == "":
		cmd = []string{"new", task.ID + " " + task.Config.Name, "--window", "做"}
	case role == "dev":
		cmd = []string{"split", "-s", h.Session, "-b", h.Blocks["run"], "--split=left", "--ratio", "66", "--focus=false"}
	case role == "run" && h.Blocks["dev"] != "":
		cmd = []string{"split", "-s", h.Session, "-b", h.Blocks["dev"], "--split=right", "--ratio", "34", "--focus=false"}
	default:
		title := "聊"
		if role == "run" {
			title = "做"
		}
		cmd = []string{"window", "new", title, "-s", h.Session, "--focus=false"}
	}
	cmd = append(cmd, "-c", task.Config.Tree, "--keep-open", "--shell=none", "--env", "FW_HOME="+h.Home, "--env", "REX_SERVER="+h.Server, "--env", "FW_HOST="+h.Mode, "--json", "--", task.Self)
	type window struct {
		IDs []string `json:"block_ids"`
	}
	var out struct {
		window
		Session string   `json:"session_id"`
		Windows []window `json:"initial_windows"`
	}
	if !h.rex(&out, append(cmd, args...)...) {
		panic("Rex 无法打开窗格")
	}
	if h.Session == "" {
		h.Session = out.Session
		out.window = out.Windows[0]
	}
	h.Blocks[role] = out.IDs[0]
	h.Save()
}

// 只允许找回动作重新打开用户关掉的裁判格。
func (h *Host) Wake(force bool) {
	defer proc.Lock(task.Dir+"host.lock", true).Close()
	if proc.Running() {
		return
	}
	h = Load(false)
	if h.Mode != "none" {
		v := h.Visible()
		if force && v == nil && h.Session != "" {
			panic("暂时连不上服务")
		}
		if !force && !v[h.Blocks["run"]] {
			return
		}
		// 找回时，登记过期的旧格可能还开着，不能替用户把它关了。
		var last proc.Record
		if h.Session != "" && (!task.Read(task.Dir+"run.json", &last) || last.Block == h.Blocks["run"]) {
			h.Close("run")
		}
	}
	h.Open("run", 0)
	time.Sleep(40 * time.Millisecond)
}
