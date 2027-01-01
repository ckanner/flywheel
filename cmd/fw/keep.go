package main

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
	"golang.org/x/sys/unix"
)

// 清理失败是诊断，不改变放行、停妥或任务的进度。删除只在持有 run.lock 时做。
type collector struct {
	names        string
	queueWarning string
	dry          bool
	notes        []string
}

func (c *collector) warn(path string, err error) {
	if err != nil && !os.IsNotExist(err) && len(c.notes) < 12 {
		c.notes = append(c.notes, fmt.Sprintf("%s（%v）", strings.TrimPrefix(path, task.Dir), err))
	}
}

func (c *collector) remove(path string, all bool) {
	if c.dry {
		c.warn(path, errors.New("尚未清理"))
		return
	}
	if !task.Current() || task.Orphaned() {
		return
	}
	if all {
		c.warn(path, task.RemoveAll(path))
	} else {
		c.warn(path, task.Unlink(path))
	}
}

func (c *collector) files(dir string) []os.DirEntry {
	list, err := task.ReadDir(task.Dir + dir)
	c.warn(dir, err)
	return list
}

// 登记和输出子目录仅由飞轮创建。旧式临时文件没有作者身份，无法断定已死时留下。
func (c *collector) slips(dir string, entries []os.DirEntry) {
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		name := e.Name()
		path := task.Dir + dir + name
		if strings.HasSuffix(name, ".tmp") || (dir == "in/probe/" || dir == "out/probe/") && strings.HasSuffix(name, ".json") {
			if r := task.FileOwner(name); r.PID > 1 && !r.Alive() {
				c.remove(path, false)
			}
		}
		if dir != "wait/" && dir != "plan-wait/" {
			continue
		}
		if id, ok := strings.CutSuffix(name, ".json.wake"); ok && task.ValidInstance(id) {
			if _, err := task.Lstat(strings.TrimSuffix(path, ".wake")); os.IsNotExist(err) {
				c.remove(path, false)
			}
			continue
		}
		if id, ok := strings.CutSuffix(name, ".json"); !ok || !task.ValidInstance(id) {
			continue
		}
		var r task.Record
		if err := task.ReadJSON(path, &r); err != nil {
			c.warn(path, err)
			continue
		}
		if r.PID > 1 && r.Born > 0 && !r.Alive() {
			if _, err := task.Lstat(path + ".wake"); err == nil {
				c.remove(path+".wake", false)
			}
			c.remove(path, false)
		}
	}
}

type expiredEntry struct {
	path string
	at   time.Time
}

func (c *collector) trim(items []expiredEntry, dirs bool) {
	slices.SortFunc(items, func(a, b expiredEntry) int {
		return cmp.Or(b.at.Compare(a.at), strings.Compare(b.path, a.path))
	})
	for _, item := range items[min(len(items), task.Keep()):] {
		if strings.Contains(c.queueWarning, item.path+"/") {
			continue
		}
		// Only the copy cleaner may remove a check tree. Dropping its
		// parent would bypass the stop deadline and invalidate the receipt.
		if strings.HasPrefix(item.path, task.Dir+"rounds/") {
			paths, err := copiesInRound(strings.TrimPrefix(item.path, task.Dir))
			if err != nil || len(paths) > 0 {
				c.warn(item.path, err)
				continue
			}
		}
		c.remove(item.path, dirs)
	}
}

func (c *collector) guards(files []os.DirEntry, role string) {
	var logs []expiredEntry
	for _, e := range files {
		id, ok := strings.CutPrefix(e.Name(), role+"-guard-")
		if !e.Type().IsRegular() || !ok || !strings.HasSuffix(id, ".out") || !task.ValidInstance(strings.TrimSuffix(id, ".out")) || strings.Contains(c.names, e.Name()) {
			continue
		}
		path := task.Dir + e.Name()
		// 与创建输出文件一起取得的锁由守护继承。拿不到就还有人在写，不能算旧输出。
		f, err := task.OpenFile(path, os.O_RDONLY|unix.O_EXLOCK|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
		if err != nil {
			if !errors.Is(err, unix.EWOULDBLOCK) {
				c.warn(path, err)
			}
			continue
		}
		st, err := f.Stat()
		f.Close()
		if err != nil {
			c.warn(path, err)
			continue
		}
		if st.Size() == 0 {
			c.remove(path, false)
		} else {
			logs = append(logs, expiredEntry{path, st.ModTime()})
		}
	}
	c.trim(logs, false)
}

func (c *collector) outputs(dir string) {
	var dirs []expiredEntry
	for _, entry := range c.files(dir) {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if dir == "rounds/" {
			if n, err := strconv.Atoi(name); err != nil || n < 1 || strconv.Itoa(n) != name {
				continue
			}
		} else if !task.ValidInstance(name) {
			continue
		}
		rel := dir + name
		if (strings.Contains(c.names, rel+"/") || strings.Contains(c.names, rel+"\"")) && !strings.Contains(c.queueWarning, task.Dir+rel+"/") {
			continue
		}
		path := task.Dir + rel
		st, err := task.Lstat(path)
		if err != nil {
			c.warn(path, err)
			continue
		}
		if st.IsDir() {
			dirs = append(dirs, expiredEntry{path, st.ModTime()})
		}
	}
	c.trim(dirs, true)
}

func leftovers(v *task.State, warning string, dry bool) string {
	if v == nil || v.Cleanup {
		return ""
	}
	c := collector{names: string(task.JSON(published{v, warning})), dry: dry}
	// 排队错误自带的 command.out 是最近一次失败本身。它照常占一份，
	// 即便重新排序到了更早的位置也不删。其他正文点名的文件单独留存。
	if strings.HasPrefix(v.JobWarning, "queue ") {
		c.queueWarning = v.JobWarning
	}
	err := proc.Protect(func() {
		root := c.files("")
		c.slips("", root)
		for _, dir := range []string{"in/", "out/", "in/probe/", "out/probe/", "wait/", "plan-wait/", "jobs/", "seats/"} {
			c.slips(dir, c.files(dir))
		}
		for _, role := range []string{"dev", "plan"} {
			c.guards(root, role)
		}
		if jobs, err := task.List("jobs"); err == nil && len(jobs) == 0 {
			c.outputs("rounds/")
			c.outputs("queue/")
		} else {
			c.warn("jobs", err)
		}
	})
	c.warn("清理", err)
	if len(c.notes) == 0 {
		return ""
	}
	return "尚未收完：" + strings.Join(c.notes, "；")
}

func (j *runner) sweepLeftovers() {
	if j.job != nil || j.Cleanup || task.Orphaned() {
		return
	}
	note := leftovers(visibleState(j.State), strings.ReplaceAll(j.Warning, j.retentionNote, ""), false)
	if note != j.retentionNote {
		j.retentionNote = note
		j.publish()
	}
}
