package task

import (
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
)

var root *os.Root
var original os.FileInfo

// 子进程可能在同名任务重建以后才开始执行。先核对打开的目录，再交给它使用。
const instanceEnv = "FW_TASK_ROOT"

var FixedTree, openingID string

const WorkPath = ".fw/"
const MailPath = WorkPath + "mail/"

func Work(file string) string       { return Config.Tree + "/" + WorkPath + file }
func Mail(file string) string       { return Config.Tree + "/" + MailPath + file }
func SameDir(info os.FileInfo) bool { return original != nil && os.SameFile(original, info) }

func MailID() string {
	if id := Instance(); id != "" {
		return id
	}
	return openingID
}

var plainArg = regexp.MustCompile("^[A-Za-z0-9_./-]+$").MatchString

func ShellArg(s string) string {
	if plainArg(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

func Ctl(op, id, home string, args ...string) string {
	cmd := "FW_HOME=" + ShellArg(home) + " fw ctl " + op + " " + ShellArg(id)
	for _, arg := range args {
		cmd += " " + ShellArg(arg)
	}
	return cmd
}

func ExpiredPane() {
	Check(fmt.Errorf("这一次开格已经过期，请用 %s", Ctl("find", ID, Home)))
}

func CheckTaskDir() error {
	info, err := os.Lstat(filepath.Clean(Dir))
	if err == nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s：任务目录是链接，不支持", Dir)
	}
	return err
}

func Attach() bool {
	if err := CheckTaskDir(); !os.IsNotExist(err) {
		Check(err)
	}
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
	if !ValidInstance(id) {
		return "", fmt.Errorf("%s：任务编号无效", path)
	}
	return id, nil
}

var ValidInstance = regexp.MustCompile(`^[0-9]+-[0-9a-f]{16}$`).MatchString

// 只有收件夹里确实有待办的停止，才能用备用编号叫起父进程。
func PendingStop() bool {
	return len(PendingStops(Files("in"))) != 0
}

func PendingStops(paths []string) (stops []string) {
	for _, p := range paths {
		var m Message
		if ReadJSON(p, &m) == nil && m.Launch == 0 && m.Op == "stop" && len(m.Args) == 0 {
			if _, err := Lstat(ReplyPath(p)); os.IsNotExist(err) {
				stops = append(stops, p)
			}
		}
	}
	return stops
}

func mayUseBackup(op, want string) bool {
	switch Role {
	case "ctl":
		return op == "state" || op == "stop" || op == "release"
	case "run", "seat":
		return op == "state" || (Role == "run" && want != "" && PendingStop())
	case "wake":
		return want != "" && PendingStop()
	case "judge":
		// 已在场的父进程也可能重启裁判。仍须核对继承的锁和父子登记。
		return want != ""
	}
	return false
}

type identity struct{ Instance, Task, Tree string }

func BindInstance(op, want string) (bool, string, error) {
	id, err := ReadInstance()
	var saved identity
	if ReadJSON(Dir+"host.json", &saved) != nil {
		saved = identity{}
	}
	// 备用编号只能补缺，不能推翻读得到的编号。
	if err != nil {
		if !ValidInstance(saved.Instance) || (Role != "ctl" || op == "open") && !mayUseBackup(op, want) {
			Check(err)
		}
		id = saved.Instance
	}
	if saved.Instance != "" && !ValidInstance(saved.Instance) {
		Check(fmt.Errorf("%shost.json 缺少有效的 Instance（任务编号）", Dir))
	}
	if (want != "" && want != id) || (saved.Instance != "" && saved.Instance != id) {
		if Role == "run" || Role == "seat" {
			ExpiredPane()
		}
		if Role == "hook" {
			return false, "", nil
		}
		Check(fmt.Errorf("原任务目录已换或任务编号不符：%smailbox.json", Dir))
	}
	FixedTree = saved.Tree
	if !filepath.IsAbs(FixedTree) {
		if !mayUseBackup(op, want) && !(Role == "ctl" && op == "pause") {
			Check(fmt.Errorf("%shost.json：缺少有效的 Tree（建立任务时的工作树）", Dir))
		}
		FixedTree = ""
	}
	Must(os.Setenv(instanceEnv, id))
	return true, saved.Task, err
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

func ChildEnv(check bool) []string {
	return slices.DeleteFunc(os.Environ(), func(kv string) bool {
		key, _, _ := strings.Cut(kv, "=")
		return key == "FW_HOST" || key == "FW_REX" || check && key == instanceEnv
	})
}

// 只在落盘时缩成相对位置。现状和读取端始终用当前的绝对路径。
func StoreChatPath(path string) string {
	if tail, ok := strings.CutPrefix(path, Dir); ok && filepath.IsLocal(tail) {
		return "./" + tail
	}
	return path
}

func ChatPath(path string) string {
	if tail, ok := strings.CutPrefix(path, "./"); ok && filepath.IsLocal(tail) {
		return Dir + tail
	}
	// 旧流水和座位分界只有绝对路径，按原任务名找回任务内的位置。
	if filepath.IsAbs(path) && !strings.HasPrefix(path, Dir) {
		base := "/tasks/" + ID + "/"
		if i := strings.LastIndex(path, base); i >= 0 && filepath.IsLocal(path[i+len(base):]) {
			return Dir + path[i+len(base):]
		}
	}
	return path
}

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
	if os.IsNotExist(err) || (err == nil && root != nil && !os.SameFile(original, now)) {
		return false
	}
	bound := Instance()
	if bound == "" {
		return true
	}
	// 清空目录不改变文件号。查不清时仍可用手里的目录收停止，不能据此认领信箱。
	var id string
	var saved identity
	primary := currentFile(Dir+"mailbox.json", &id)
	backup := currentFile(Dir+"host.json", &saved)
	if primary == nil && ValidInstance(id) && id != bound {
		return false
	}
	if backup == nil && ((saved.Task != "" && saved.Task != ID) || (ValidInstance(saved.Instance) && saved.Instance != bound)) {
		return false
	}
	return !os.IsNotExist(primary) || !os.IsNotExist(backup)
}

// Current 是每次写入前用两份登记检查“是否已换”的快照，不认领信箱。
// 每次只看一次，否则一个损坏的编号能让每次报告读错本身也等两秒。
// 真正使用编号仍须通过 BindInstance、CheckInstance 和原件核对。
func currentFile(path string, v any) error {
	f, err := readPath(path, func(p string) (*os.File, error) { return onceOpenFile(p, os.O_RDONLY, 0) })
	if err != nil {
		return err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, JSONLimit+1))
	if err != nil {
		return err
	}
	if len(b) > JSONLimit {
		return io.ErrShortBuffer
	}
	return decodeJSON(path, b, v, false)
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

var errTaskChanged = errors.New("原任务目录已不存在或已换")

func checkChange(name string) error {
	if Instance() != "" && !Current() {
		return fmt.Errorf("%w：%s", errTaskChanged, Dir)
	}
	return checkDir(name)
}

// 信箱、座位和对话记录都可能在检查和打开之间被换掉。先不等待地打开，再检查实际读的文件。
func OpenFile(path string, flags int, mode os.FileMode) (*os.File, error) {
	if flags&(os.O_EXCL|os.O_TRUNC|os.O_APPEND|os.O_WRONLY) != 0 {
		return onceOpenFile(path, flags, mode)
	}
	return SystemRead(func() (*os.File, error) { return onceOpenFile(path, flags, mode) })
}

func onceOpenFile(path string, flags int, mode os.FileMode) (*os.File, error) {
	if flags&(os.O_RDWR|os.O_WRONLY) != 0 {
		return openPath(path, flags, mode)
	}
	f, err := openPath(path, flags|syscall.O_NONBLOCK, mode)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = errors.New("不是普通文件")
	}
	if err != nil {
		f.Close()
		return nil, &os.PathError{Op: "读取", Path: path, Err: err}
	}
	return f, nil
}

func openPath(path string, flags int, mode os.FileMode) (*os.File, error) {
	if name, ok := relative(path); ok {
		check := checkDir
		if flags&(os.O_WRONLY|os.O_RDWR|os.O_CREATE|os.O_TRUNC) != 0 {
			check = checkChange
		}
		if err := check(filepath.Dir(name)); err != nil {
			return nil, err
		}
		// macOS 上并发 openat(O_CREAT) 可能错报 ENOENT。只在确实撞上别人的创建时重开一次。
		create := flags&os.O_CREATE != 0 && flags&os.O_EXCL == 0
		if create {
			flags &^= os.O_CREATE
		}
		f, err := root.OpenFile(name, flags, mode)
		if create && os.IsNotExist(err) {
			f, err = root.OpenFile(name, flags|os.O_CREATE|os.O_EXCL, mode)
			if os.IsExist(err) {
				f, err = root.OpenFile(name, flags, mode)
			}
		}
		if e, ok := err.(*os.PathError); ok {
			e.Path = path
		}
		return f, err
	}
	return os.OpenFile(path, flags, mode)
}

func open(path string) (*os.File, error) { return OpenFile(path, os.O_RDONLY, 0) }

func Stat(path string) (os.FileInfo, error) {
	return SystemRead(func() (os.FileInfo, error) { return onceStat(path) })
}

func onceStat(path string) (os.FileInfo, error) {
	if name, ok := relative(path); ok {
		if err := checkDir(filepath.Dir(name)); err != nil {
			return nil, err
		}
		return root.Stat(name)
	}
	return os.Stat(path)
}

func Lstat(path string) (os.FileInfo, error) {
	return SystemRead(func() (os.FileInfo, error) { return onceLstat(path) })
}

func onceLstat(path string) (os.FileInfo, error) {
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
		if err := checkChange(filepath.Dir(name)); err != nil {
			return err
		}
		return root.Remove(name)
	}
	return os.Remove(path)
}

func RemoveAll(path string) error {
	if name, ok := relative(path); ok {
		if err := checkChange(name); err != nil {
			if errors.Is(err, errTaskChanged) {
				return nil
			}
			return err
		}
		return root.RemoveAll(name)
	}
	return os.RemoveAll(path)
}

func ReadDir(path string) ([]os.DirEntry, error) {
	return SystemRead(func() ([]os.DirEntry, error) { return onceReadDir(path) })
}

func onceReadDir(path string) ([]os.DirEntry, error) {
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
		if err := checkChange(filepath.Dir(name)); err != nil {
			return err
		}
		return root.Chtimes(name, t, t)
	}
	return os.Chtimes(path, t, t)
}

func Rotate(path string) error {
	if name, ok := relative(path); ok {
		if err := checkChange(filepath.Dir(name)); err != nil {
			return err
		}
		return root.Rename(name, name+".1")
	}
	return os.Rename(path, path+".1")
}

func LoadSpec() {
	Must(ReadJSON(Dir+"spec.json", &Config))
	// The judge and state inspector replay from the initial spec. Subprocesses
	// starting after approval use the projection that was published before launch.
	if (Config.Brief != "" || Config.Order != "") && (Role == "seat" || Role == "hook" || Role == "stage") {
		var v struct{ CurrentBuild *Build }
		Must(ReadJSON(Dir+"state.json", &v))
		Config.Activate(v.CurrentBuild)
		if !Config.Independent() {
			panic("作者与评审的提供方冲突")
		}
	}
	if FixedTree != "" {
		Config.Tree = FixedTree
	}
}
