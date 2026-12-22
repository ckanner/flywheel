package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

func mailboxIDs(key, path string, release bool) (ours, owner, place string, err error) {
	for file, id := range map[string]*string{key: &ours, path: &owner} {
		if file == key && task.Instance() != "" {
			if err := task.CheckInstance(release); err != nil {
				return "", "", "", err
			}
			ours = task.Instance()
			continue
		}
		if err := task.ReadJSON(file, id); err != nil {
			if !os.IsNotExist(err) {
				return "", "", "", err
			}
		} else if *id == "" {
			return "", "", "", fmt.Errorf("%s：信箱归属编号为空", file)
		}
	}
	// 任务编号没有空格。只分一次，目录名里的空格原样保留。旧登记只有编号。
	if owner != "" {
		owner, place, _ = strings.Cut(owner, " ")
		if owner == "" {
			return "", "", "", fmt.Errorf("%s：信箱归属编号为空", path)
		}
	}
	return ours, owner, place, nil
}

// 复核不重新认领。归属丢失时保留原件，避免把本任务的信归档。
func (j *runner) confirmMailbox() {
	dir := task.Config.Tree + "/.fw/"
	lock, err := proc.Lock(dir+"mailbox.lock", time.Now().Add(time.Second))
	task.Check(err)
	defer lock.Close()
	path := dir + "mailbox.json"
	ours, owner, _, err := mailboxIDs(task.Dir+"mailbox.json", path, false)
	task.Check(err)
	if (ours == "" || owner != ours) && !task.Orphaned() {
		j.record("mailbox", facts{ID: path + "：信箱归属已变"})
	}
}

// 按原任务的位置查，即使两个数据目录里任务同名也不能跳过。
// 原目录已经搬走时，还要看它是否搬到了当前 FW_HOME。
func previousOwner(owner, place string) error {
	if place == "" {
		return fmt.Errorf("旧信箱登记没有数据目录，请在原 FW_HOME 下找回并停止原任务，再按继续")
	}
	token := regexp.MustCompile(`^[0-9]+-[0-9a-f]{16}$`)
	if !token.MatchString(owner) || !filepath.IsAbs(place) || filepath.Clean(place) != place || filepath.Base(filepath.Dir(place)) != "tasks" {
		return fmt.Errorf("无法确认信箱归属：%q，%q", owner, place)
	}
	dirs := []string{place}
	if local := filepath.Join(task.Home, "tasks", filepath.Base(place)); local != place {
		dirs = append(dirs, local)
	}
	for _, dir := range dirs {
		info, err := os.Lstat(dir)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("无法核对任务目录 %s", dir)
		}
		var id string
		if err := task.ReadJSON(dir+"/mailbox.json", &id); err != nil {
			return err
		}
		if id == owner {
			return fmt.Errorf("信箱正由另一件事使用：%s", dir)
		}
		if !token.MatchString(id) {
			return fmt.Errorf("%s/mailbox.json：任务编号无效", dir)
		}
		var saved struct{ Instance string }
		if err := task.ReadJSON(dir+"/host.json", &saved); err != nil {
			return err
		}
		if saved.Instance != "" && saved.Instance != id {
			return fmt.Errorf("%s 的两份任务编号不符", dir)
		}
	}
	return nil
}

// 任务目录和工作树各存一份相同的编号。裁判不在时也保留归属，
// 直到 stop 已经收完客户端。换任务只归档通信文件，保留对应表。
func mailbox(release bool, end time.Time) string {
	dir := task.Config.Tree + "/.fw/"
	task.Mk(dir)
	lock, err := proc.Lock(dir+"mailbox.lock", end)
	if err != nil {
		return err.Error()
	}
	defer lock.Close()
	// 等锁时可能已经搬家。旧进程不能把新位置改回去，也不能替接手者放掉信箱。
	if !task.Current() {
		return "原任务目录已不存在或已换：" + task.Dir
	}
	key, path := task.Dir+"mailbox.json", dir+"mailbox.json"
	ours, owner, place, err := mailboxIDs(key, path, release)
	if err != nil {
		return err.Error()
	}
	if release {
		if owner != "" && owner == ours {
			task.Remove(path)
		}
		return ""
	}
	here := filepath.Clean(task.Dir)
	if owner != "" && owner == ours && place != here {
		// 即使旧客户端还没关，也要先让别的任务知道信箱已经搬到哪里。
		task.Save(path, ours+" "+here)
	}
	if owner != ours && owner != "" {
		if err := previousOwner(owner, place); err != nil {
			return err.Error()
		}
	}
	ignore := dir + ".gitignore"
	if _, err := os.Lstat(ignore); os.IsNotExist(err) {
		tmp := ignore + "." + task.Token()
		task.Put(tmp, []byte("*\n"), 0600)
		task.Point("link")
		if err := os.Link(tmp, ignore); err != nil && !os.IsExist(err) {
			task.Must(err)
		}
		task.Remove(tmp)
	}
	if b, err := task.ReadFile(ignore, 1<<20); err != nil {
		return err.Error()
	} else if string(b) != "*\n" {
		return "请检查 " + ignore
	}
	if owner == "" {
		if _, err := os.Lstat(path); err == nil {
			return path + "：信箱归属已变"
		} else if !os.IsNotExist(err) {
			return err.Error()
		}
	}
	for _, role := range []string{"dev", "plan"} {
		var r proc.Client
		file := dir + role + ".json"
		if err := task.ReadJSON(file, &r); err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return err.Error()
		}
		if r.PID <= 1 || r.Born <= 0 {
			return file + "：缺少有效进程号或出生时间"
		}
		if r.Alive() {
			if owner == "" || owner != ours {
				return fmt.Sprintf("旧客户端进程 %d 仍在使用信箱，请关闭后按继续", r.PID)
			}
			if r.Home != "" && r.Home != task.Home {
				return fmt.Sprintf("任务已搬家，客户端进程 %d 仍向 %s 报信，请关闭后按继续", r.PID, r.Home)
			}
		}
	}
	if owner != "" && owner == ours {
		return ""
	}
	if ours == "" {
		ours = task.Token()
		task.Save(key, ours)
	}
	for _, name := range []string{"inbox", "done", "question.json", "dispute.json"} {
		if _, err := os.Lstat(dir + name); err == nil {
			task.Point("archive")
			task.Must(os.Rename(dir+name, dir+"archive-"+ours+"-"+name))
		} else if !os.IsNotExist(err) {
			return err.Error()
		}
	}
	task.Save(path, ours+" "+here)
	return ""
}

func (j *runner) bindMailbox() {
	if !j.Stopped {
		why := mailbox(false, time.Now().Add(time.Second))
		if !task.Orphaned() {
			j.record("mailbox", facts{ID: why})
		}
	}
}
