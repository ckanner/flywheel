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
func (j *runner) confirmMailbox() bool {
	dir := task.Config.Tree + "/.fw/"
	lock, err := proc.Lock(dir+"mailbox.lock", time.Now().Add(time.Second))
	task.Check(err)
	defer lock.Close()
	path := dir + "mailbox.json"
	ours, owner, place, err := mailboxIDs(task.Dir+"mailbox.json", path, false)
	task.Check(err)
	if (ours == "" || owner != ours) && !task.Orphaned() {
		var change mailboxChange
		why := change.otherOwner(dir, ours, owner, place, false)
		j.record("mailbox", facts{ID: why})
		return change.occupied
	}
	return false
}

var mailboxToken = regexp.MustCompile(`^[0-9]+-[0-9a-f]{16}$`)

type mailboxChange struct {
	notice   string
	occupied bool
}

func registeredTo(id, place string) string {
	return fmt.Sprintf("%s（编号 %s，目录 %s）", filepath.Base(place), id, place)
}

func archivedOwner(prefix string) (id, place string, err error) {
	var raw string
	err = task.ReadJSON(prefix+"-mailbox.json", &raw)
	if os.IsNotExist(err) {
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	id, place, _ = strings.Cut(raw, " ")
	if !mailboxToken.MatchString(id) || !filepath.IsAbs(place) {
		return "", "", fmt.Errorf("%s-mailbox.json：归档的信箱登记不完整", prefix)
	}
	return id, place, nil
}

// 只有认领时才可能接过空出来的信箱。原主回来时不能凭新主暂时失联把信箱抢回去。
func (c *mailboxChange) otherOwner(dir, ours, owner, place string, claim bool) string {
	if owner == "" {
		return dir + "mailbox.json：信箱归属已变"
	}
	if place == "" {
		return "旧信箱登记没有数据目录，请在原 FW_HOME 下找回并停止原任务，再按继续"
	}
	if !mailboxToken.MatchString(owner) || !filepath.IsAbs(place) || filepath.Clean(place) != place || filepath.Base(filepath.Dir(place)) != "tasks" {
		return fmt.Sprintf("无法确认信箱归属：%q，%q", owner, place)
	}
	prefix := dir + "archive-" + owner
	old, _, err := archivedOwner(prefix)
	wasOurs := ours != "" && old == ours
	if claim && !wasOurs && err == nil {
		exists, err := previousOwner(owner, place)
		if err != nil {
			return err.Error()
		}
		if !exists {
			return ""
		}
	}
	c.occupied = true
	archive := "没找到本任务的旧信归档"
	// 不同任务都能有第 1 封信，只有随信归档的原登记能认出这一件的信。
	if wasOurs {
		inbox := prefix + "-inbox"
		files, readErr := os.ReadDir(inbox)
		if readErr != nil && !os.IsNotExist(readErr) {
			err = readErr
		}
		for _, f := range files {
			if f.Type().IsRegular() && strings.HasSuffix(f.Name(), ".md") {
				archive = "本任务的旧信归档在 " + inbox
				break
			}
		}
	}
	if err != nil {
		archive = "无法核对旧信归档：" + err.Error()
	}
	return fmt.Sprintf("信箱现归 %s。%s。请换一棵工作树，或者先停掉那一件再按继续", registeredTo(owner, place), archive)
}

// 按原任务的位置查，即使两个数据目录里任务同名也不能跳过。
// 原目录已经搬走时，还要看它是否搬到了当前 FW_HOME。
func previousOwner(owner, place string) (bool, error) {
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
			return false, err
		}
		if !info.IsDir() {
			return false, fmt.Errorf("无法核对任务目录 %s", dir)
		}
		var id string
		if err := task.ReadJSON(dir+"/mailbox.json", &id); err != nil {
			return false, err
		}
		if id == owner {
			return true, nil
		}
		if !mailboxToken.MatchString(id) {
			return false, fmt.Errorf("%s/mailbox.json：任务编号无效", dir)
		}
		var saved struct{ Instance string }
		if err := task.ReadJSON(dir+"/host.json", &saved); err != nil {
			return false, err
		}
		if saved.Instance != "" && saved.Instance != id {
			return false, fmt.Errorf("%s 的两份任务编号不符", dir)
		}
	}
	return false, nil
}

// 任务目录和工作树各存一份相同的编号。裁判不在时也保留归属，
// 直到 stop 已经收完客户端。换任务只归档通信文件，保留对应表。
func mailbox(release bool, end time.Time) string {
	var change mailboxChange
	return change.bind(release, end)
}

func (c *mailboxChange) bind(release bool, end time.Time) string {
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
		if why := c.otherOwner(dir, ours, owner, place, true); why != "" {
			return why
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
	if ours == "" {
		ours = task.Token()
		task.Save(key, ours)
	}
	prefix := dir + "archive-" + ours
	if owner == ours {
		if c.notice != "" {
			return ""
		}
		// 改完登记、还没记流水就退出，也能从同一批归档补出接手说明。
		owner, place, err = archivedOwner(prefix)
		if err != nil {
			c.notice = "信箱已登记给本任务，无法核对原登记：" + err.Error()
			return ""
		}
	} else if err := archiveMailbox(dir, prefix, owner, place); err != nil {
		return err.Error()
	} else {
		task.Save(path, ours+" "+here)
	}
	if owner != "" {
		c.notice = fmt.Sprintf("已接手原登记给 %s 的信箱。旧信和回执的归档前缀为 %s", registeredTo(owner, place), prefix)
	}
	return ""
}

func archiveMailbox(dir, prefix, owner, place string) error {
	if owner == "" {
		// 一件任务可能多次领回已释放的信箱，不能覆盖更早的旧信。
		prefix += "-free-" + task.Token()
	} else {
		// 登记最后才原子替换。先把原登记和信归在一起，中途重来仍用同一个前缀。
		task.Save(prefix+"-mailbox.json", owner+" "+place)
	}
	for _, name := range []string{"inbox", "done", "question.json", "dispute.json"} {
		if _, err := os.Lstat(dir + name); err == nil {
			task.Point("archive")
			if err := os.Rename(dir+name, prefix+"-"+name); err != nil {
				return err
			}
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func (j *runner) bindMailbox() bool {
	change := mailboxChange{notice: j.MailboxNotice}
	if !j.Stopped {
		why := change.bind(false, time.Now().Add(time.Second))
		if !task.Orphaned() {
			j.record("mailbox", facts{ID: why, Notice: change.notice})
		}
	}
	return change.occupied
}
