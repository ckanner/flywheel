package task

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var root *os.Root
var original os.FileInfo

// 子进程可能在同名任务重建以后才开始执行。先核对打开的目录，再交给它使用。
const instanceEnv = "FW_TASK_ROOT"

func Attach() bool {
	r, err := os.OpenRoot(Dir)
	if os.IsNotExist(err) {
		if Role == "hook" {
			return false
		}
		Check(fmt.Errorf("没有这件事：%s（%s）", ID, Dir))
	}
	Must(err)
	info, err := r.Stat(".")
	Must(err)
	root, original = r, info
	return true
}

// 任务侧的信箱编号从开任务起保留，释放工作树信箱也不删。重启或搬盘不能靠文件号认它。
func ReadInstance() (string, error) {
	path := Dir + "mailbox.json"
	var id string
	if err := ReadJSON(path, &id); err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("缺少任务编号文件：%s", path)
		}
		return "", fmt.Errorf("无法确认任务编号 %s：%w", path, err)
	}
	if !validInstance(id) {
		return "", fmt.Errorf("%s：任务编号无效", path)
	}
	return id, nil
}

func validInstance(id string) bool {
	return Generation(id).Valid() && !strings.ContainsAny(id, "\x00 \t\r\n")
}

// 只有收件夹里确实有待办的停止，才能用备用编号叫起父进程。
func pendingStop() bool {
	for _, p := range Files("in") {
		var m Message
		if ReadJSON(p, &m) == nil && m.Launch == 0 && m.Op == "stop" && len(m.Args) == 0 {
			if _, err := Lstat(ReplyPath(p)); os.IsNotExist(err) {
				return true
			}
		}
	}
	return false
}

func mayUseBackup(op, want string) bool {
	switch Role {
	case "ctl":
		return op == "state" || op == "stop"
	case "wake", "run":
		return want != "" && pendingStop()
	case "judge":
		// 已在场的父进程也可能重启裁判。仍须核对继承的锁和父子登记。
		return want != ""
	}
	return false
}

func BindInstance(op string) bool {
	id, err := ReadInstance()
	want := os.Getenv(instanceEnv)
	var saved struct{ Instance string }
	if Role == "ctl" && op == "open" {
		want = ""
	} else if ReadJSON(Dir+"host.json", &saved) != nil {
		saved.Instance = ""
	}
	// 备用编号只能补缺，不能推翻读得到的编号。
	if err != nil {
		if !validInstance(saved.Instance) || !mayUseBackup(op, want) {
			Check(err)
		}
		id = saved.Instance
	}
	if (want != "" && want != id) || (saved.Instance != "" && saved.Instance != id) {
		if Role == "hook" {
			return false
		}
		Check(fmt.Errorf("原任务目录已换或任务编号不符：%smailbox.json", Dir))
	}
	Must(os.Setenv(instanceEnv, id))
	return true
}

func Instance() string {
	if root == nil {
		return ""
	}
	return os.Getenv(instanceEnv)
}

func CheckInstance(release bool) error {
	if bound := Instance(); bound != "" {
		id, err := ReadInstance()
		if err != nil {
			// 停止时可以拿已确认的编号去释放同号信箱，不能凭它认领或重建信箱。
			if release {
				return nil
			}
			return err
		}
		if id != bound {
			return fmt.Errorf("%smailbox.json：任务编号已变", Dir)
		}
	}
	return nil
}

func InstanceEnv() string { return instanceEnv + "=" + Instance() }

// Git 和客户端只能接收路径。让同名任务的私有目录也不同，迟到的写入不能命中新任务的文件。
func PrivateDir(name string) string {
	if id := Instance(); id != "" {
		name += "-" + id
	}
	return Dir + name
}

// 这次比较供进程决定是否退出。文件操作本身走目录描述符，不能靠比较和操作之间没人换目录。
func Current() bool {
	now, err := os.Stat(Dir)
	if err != nil {
		// 上层目录暂时不可读时，手里的目录仍可用。只有确认消失才放手。
		return !os.IsNotExist(err)
	}
	return root == nil || os.SameFile(original, now)
}

// 工作树、全局锁等不在任务目录里，仍由调用者指定位置。
func relative(path string) (string, bool) {
	if root == nil || !filepath.IsAbs(path) {
		return "", false
	}
	path = filepath.Clean(path)
	if path == filepath.Clean(Dir) {
		return ".", true
	}
	return strings.CutPrefix(path, Dir)
}

// 逐级点名链接，目录尚未建完时只查已有的部分。真正的访问仍由 Root 限制范围。
func dirStatus(name string) error {
	var part string
	for elem := range strings.SplitSeq(name, "/") {
		if elem == "." {
			continue
		}
		part = filepath.Join(part, elem)
		info, err := root.Lstat(part)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%s：不支持把任务子目录换成指到别处的链接", Dir+part)
		}
		if !info.IsDir() {
			return fmt.Errorf("%s 不是目录", Dir+part)
		}
	}
	return nil
}

func checkDir(name string) error {
	err := dirStatus(name)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func OpenFile(path string, flags int, mode os.FileMode) (*os.File, error) {
	if name, ok := relative(path); ok {
		if err := checkDir(filepath.Dir(name)); err != nil {
			return nil, err
		}
		f, err := root.OpenFile(name, flags, mode)
		if e, ok := err.(*os.PathError); ok {
			e.Path = path
		}
		return f, err
	}
	return os.OpenFile(path, flags, mode)
}

func open(path string) (*os.File, error) { return OpenFile(path, os.O_RDONLY, 0) }

func Stat(path string) (os.FileInfo, error) {
	if name, ok := relative(path); ok {
		if err := checkDir(filepath.Dir(name)); err != nil {
			return nil, err
		}
		return root.Stat(name)
	}
	return os.Stat(path)
}

func Lstat(path string) (os.FileInfo, error) {
	if name, ok := relative(path); ok {
		if err := checkDir(filepath.Dir(name)); err != nil {
			return nil, err
		}
		return root.Lstat(name)
	}
	return os.Lstat(path)
}

func Unlink(path string) error {
	if name, ok := relative(path); ok {
		if err := checkDir(filepath.Dir(name)); err != nil {
			return err
		}
		return root.Remove(name)
	}
	return os.Remove(path)
}

func RemoveAll(path string) error {
	if name, ok := relative(path); ok {
		if err := checkDir(name); err != nil {
			return err
		}
		return root.RemoveAll(name)
	}
	return os.RemoveAll(path)
}

func ReadDir(path string) ([]os.DirEntry, error) {
	if name, ok := relative(path); ok {
		if err := checkDir(name); err != nil {
			return nil, err
		}
		return fs.ReadDir(root.FS(), name)
	}
	return os.ReadDir(path)
}

func FS(dir string) fs.FS {
	if name, ok := relative(dir); ok {
		Check(checkDir(name))
		tree, err := fs.Sub(root.FS(), name)
		Must(err)
		return tree
	}
	return os.DirFS(dir)
}

func chtimes(path string, t time.Time) error {
	if name, ok := relative(path); ok {
		if err := checkDir(filepath.Dir(name)); err != nil {
			return err
		}
		return root.Chtimes(name, t, t)
	}
	return os.Chtimes(path, t, t)
}

func Rotate(path string) error {
	if name, ok := relative(path); ok {
		if err := checkDir(filepath.Dir(name)); err != nil {
			return err
		}
		return root.Rename(name, name+".1")
	}
	return os.Rename(path, path+".1")
}
