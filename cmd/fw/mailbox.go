package main

import (
	"os"
	"time"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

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
	var ours, owner string
	key, path := task.Dir+"mailbox.json", dir+"mailbox.json"
	task.Read(key, &ours)
	task.Read(path, &owner)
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
	if b, err := os.ReadFile(ignore); err != nil || string(b) != "*\n" {
		return "请检查 .fw/.gitignore"
	}
	if owner != "" {
		return ""
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		return "信箱归属不明"
	}
	for _, role := range []string{"dev", "plan"} {
		var r proc.Record
		if task.Read(dir+role+".json", &r) && r.Alive() {
			return "旧客户端仍在使用信箱"
		}
	}
	if ours == "" {
		ours = task.Token()
		task.Save(key, ours)
	}
	for _, name := range []string{"inbox", "done", "question.json", "dispute.json"} {
		if _, err := os.Lstat(dir + name); !os.IsNotExist(err) {
			task.Point("archive")
			task.Must(os.Rename(dir+name, dir+"archive-"+ours+"-"+name))
		}
	}
	task.Save(path, ours)
	return ""
}

func (j *runner) bindMailbox() {
	if !j.Stopped {
		j.record("mailbox", facts{ID: mailbox(false, time.Now().Add(time.Second))})
	}
}
