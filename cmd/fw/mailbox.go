package main

import (
	"fmt"
	"os"
	"time"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

func mailboxIDs(key, path string, release bool) (ours, owner string, err error) {
	for file, id := range map[string]*string{key: &ours, path: &owner} {
		if file == key && task.Instance() != "" {
			if err := task.CheckInstance(release); err != nil {
				return "", "", err
			}
			ours = task.Instance()
			continue
		}
		if err := task.ReadJSON(file, id); err != nil {
			if !os.IsNotExist(err) {
				return "", "", err
			}
		} else if *id == "" {
			return "", "", fmt.Errorf("%s：信箱归属编号为空", file)
		}
	}
	return ours, owner, nil
}

// 复核不重新认领。归属丢失时保留原件，避免把本任务的信归档。
func (j *runner) confirmMailbox() {
	dir := task.Config.Tree + "/.fw/"
	lock, err := proc.Lock(dir+"mailbox.lock", time.Now().Add(time.Second))
	task.Check(err)
	defer lock.Close()
	path := dir + "mailbox.json"
	ours, owner, err := mailboxIDs(task.Dir+"mailbox.json", path, false)
	task.Check(err)
	if (ours == "" || owner != ours) && !task.Orphaned() {
		j.record("mailbox", facts{ID: path + "：信箱归属已变"})
	}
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
	key, path := task.Dir+"mailbox.json", dir+"mailbox.json"
	ours, owner, err := mailboxIDs(key, path, release)
	if err != nil {
		return err.Error()
	}
	if release {
		if owner != "" && owner == ours {
			task.Remove(path)
		}
		return ""
	}
	if owner != ours && owner != "" {
		return "信箱正由另一件事使用"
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
	if owner != "" {
		return ""
	}
	if _, err := os.Lstat(path); err == nil {
		return path + "：信箱归属已变"
	} else if !os.IsNotExist(err) {
		return err.Error()
	}
	for _, role := range []string{"dev", "plan"} {
		var r proc.Record
		if err := r.Load(dir + role + ".json"); err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return err.Error()
		}
		if r.Alive() {
			return "旧客户端仍在使用信箱"
		}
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
	task.Save(path, ours)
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
