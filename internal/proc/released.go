package proc

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/ckanner/flywheel/internal/task"
	"golang.org/x/sys/unix"
)

var releasedName = regexp.MustCompile(`^released-[0-9]+-[0-9A-Za-z]+$`)

type released struct {
	name    string
	info    os.FileInfo
	changed time.Time
}

// 只在原工作树、信箱锁内按目录的改名时间排序，不信文件名里的时间，也不跟随链接。
func Released(end time.Time) string {
	if task.Config.Tree == "" || !task.Current() {
		return ""
	}
	work := filepath.Clean(task.Work(""))
	info, err := os.Lstat(work)
	if os.IsNotExist(err) {
		return ""
	}
	if err != nil || !info.IsDir() {
		return "无法核实旧信箱目录 " + work
	}
	lock, err := Lock(task.Work("mailbox.lock"), end)
	if err != nil {
		return err.Error()
	}
	defer lock.Close()
	root, err := os.OpenRoot(work)
	if err != nil {
		return err.Error()
	}
	defer root.Close()
	if again, e := root.Stat("."); e != nil || !os.SameFile(info, again) {
		return "旧信箱目录已换 " + work
	}
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return err.Error()
	}
	var all []released
	for _, e := range entries {
		if !e.IsDir() || !releasedName.MatchString(e.Name()) {
			continue
		}
		st, err := root.Lstat(e.Name())
		if err != nil || !st.IsDir() {
			return "无法核实旧信箱 " + task.Work(e.Name())
		}
		all = append(all, released{e.Name(), st, time.Unix(0, st.Sys().(*syscall.Stat_t).Ctimespec.Nano())})
	}
	slices.SortFunc(all, func(a, b released) int { return b.changed.Compare(a.changed) })
	if len(all) <= task.Keep() {
		return ""
	}
	if err = CheckOriginal(); err != nil {
		return err.Error()
	}
	left := 0
	var why error
	for _, r := range all[min(len(all), task.Keep()):] {
		if time.Now().After(end) || !task.Current() || task.Orphaned() {
			return "还没有核实全部旧信箱 " + work
		}
		if err := r.remove(root); err != nil {
			left++
			if why == nil {
				why = fmt.Errorf("%s：%w", r.name, err)
			}
		}
	}
	if left > 0 {
		return fmt.Sprintf("%s 仍有 %d 份旧信箱没收，%v", task.Work(""), left, why)
	}
	return ""
}

func (r released) remove(work *os.Root) error {
	dir, err := work.OpenRoot(r.name)
	if err != nil {
		return err
	}
	defer dir.Close()
	if now, e := dir.Stat("."); e != nil || !os.SameFile(now, r.info) {
		return errors.New("目录已换")
	}
	const label = "mailbox.json"
	f, err := dir.OpenFile(label, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > task.JSONLimit {
		return errors.New("登记不是可读的普通文件")
	}
	data, err := io.ReadAll(io.LimitReader(f, task.JSONLimit+1))
	var raw string
	if err != nil || len(data) > task.JSONLimit || json.Unmarshal(data, &raw) != nil {
		return errors.New("登记读不了")
	}
	id, path, _ := strings.Cut(raw, " ")
	if !task.ValidInstance(id) || !filepath.IsAbs(path) || path != filepath.Clean(path) || filepath.Base(filepath.Dir(path)) != "tasks" {
		return errors.New("登记无效")
	}
	m := MailEvidence{MailScene: MailScene{Box: "别号", Place: "异处"}, ID: id, Path: path}
	m.location()
	if !m.CanTouch() {
		return fmt.Errorf("不能确认已停止（%s）", m.There)
	}
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.Name() != label {
			if err := dir.RemoveAll(e.Name()); err != nil {
				return err
			}
		}
	}
	// 最后才删登记。中途失败，下次仍能核对主人。
	if current, e := dir.Lstat(label); e != nil || !os.SameFile(st, current) {
		return errors.New("登记已换")
	}
	if current, e := work.Lstat(r.name); e != nil || !os.SameFile(r.info, current) {
		return errors.New("目录已换")
	}
	if err := dir.Remove(label); err != nil {
		return err
	}
	return work.Remove(r.name)
}
