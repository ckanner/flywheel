package task

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ckanner/flywheel/internal/gate"
)

var Home, Dir, ID, Role, Self string
var Config Spec

type Client struct {
	Door    string
	Command []string
}
type Spec struct {
	Name, Tree                    string
	Segments                      int
	Dev, Plan                     Client
	Check, Review, Verify, Appeal []string
	MS                            struct{ Poll, Grace, Lost, Hook, Git, Rex, Judge, Seat, Run, Ready, Wake, Job, Startup int }
}

func Init(role, id string) {
	FixedTree, openingID = "", Token()
	Role, ID, Home = role, id, os.Getenv("FW_HOME")
	if role == "ctl" {
		Must(os.Unsetenv(instanceEnv))
	}
	if strings.ContainsAny(id, " \t\r\n") || !filepath.IsLocal(id) || filepath.Base(id) != id || id == "." || id == "" {
		panic("任务编号无效")
	}
	if Home == "" {
		Home = filepath.Join(os.Getenv("HOME"), ".flywheel", "rex")
	}
	Home, _ = filepath.Abs(Home)
	Self, _ = os.Executable()
	Dir = filepath.Join(Home, "tasks", ID) + "/"
	Config.MS.Poll, Config.MS.Grace, Config.MS.Lost, Config.MS.Hook = defaultPollMS, defaultGraceMS, defaultLostMS, defaultHookMS
	Config.MS.Job, Config.MS.Startup = 0, 0
	Config.MS.Git, Config.MS.Rex = defaultGitMS, defaultRexMS
	Config.MS.Judge, Config.MS.Seat = defaultJudgeMS, defaultSeatMS
	Config.MS.Run, Config.MS.Ready, Config.MS.Wake = defaultRunMS, defaultReadyMS, defaultWakeMS
}

// 监管和投递停止不能依赖规格完好。由裁判正式读规格时报告错误。
func OptionalSpec() Spec {
	var spec Spec
	path := Dir + "spec.json"
	if info, err := Stat(path); err == nil && info.Mode().IsRegular() && ReadJSON(path, &spec) == nil {
		return spec
	}
	return Spec{}
}

func Must(err error) {
	if err != nil {
		panic(err)
	}
}
func Num(i int) string { return strconv.Itoa(i) }
func Now() int64       { return time.Now().UnixMilli() }
func Token() string {
	var b [8]byte
	rand.Read(b[:])
	return fmt.Sprintf("%d-%x", time.Now().UnixNano(), b)
}
func JSON(v any) []byte { b, e := json.Marshal(v); Must(e); return b }

// 只在能够放弃本次观察的边界接住读错，写入失败仍由父进程监管。
type Unclear struct{ error }

func (e Unclear) Unwrap() error { return e.error }

func Check(err error) {
	if err != nil {
		panic(Unclear{err})
	}
}

const (
	ReadLimit = 3
	ReadGap   = time.Second
)

// JSON 解析失败也带 PathError。文件和目录用反、锁忙或不存在，也不用再等。
func ReadIO(err error) bool {
	var errno syscall.Errno
	return !os.IsNotExist(err) && errors.As(err, &errno) &&
		errno != syscall.EISDIR && errno != syscall.ENOTDIR && errno != syscall.EWOULDBLOCK
}

// 在第 n 回（从 1 数）失败后决定要不要隔 ReadGap 再试，不超过 end。
func RetryWait(n int, end time.Time) bool {
	if n >= ReadLimit || (!end.IsZero() && time.Until(end) <= ReadGap) {
		return false
	}
	select {
	case <-ParentGone():
		return false
	case <-time.After(ReadGap):
		return true
	}
}

// 没有下一轮的地方原地重看：系统读不了隔一秒看一眼，最多三眼，不超过期限。
func RetryRead(end time.Time, fn func() error) error {
	for n := 1; ; n++ {
		err := fn()
		if err == nil || !ReadIO(err) || !RetryWait(n, end) {
			return err
		}
	}
}

func Try(fn func()) (err error) {
	defer func() {
		if e := recover(); e != nil {
			if problem, ok := e.(Unclear); ok {
				err = problem.error
			} else {
				panic(e)
			}
		}
	}()
	fn()
	return nil
}

// 读不到却能看到目录项，可能是刚刚改名到位，也可能是断链。
// 只重试一次。仍有目录项时不能把找不到目标当成路径不存在。
func readPath[T any](path string, read func(string) (T, error)) (T, error) {
	var value T
	var err error
	for range 2 {
		value, err = read(path)
		if !os.IsNotExist(err) {
			return value, err
		}
		if _, check := Lstat(path); check != nil {
			return value, check
		}
	}
	return value, fmt.Errorf("无法读取 %s：%v", path, err)
}

func ReadFile(path string, limit int64) ([]byte, error) {
	b, err := ReadAfter(path, 0, limit)
	if err == io.ErrShortBuffer {
		return nil, fmt.Errorf("%s 超过 %d 字节", path, limit)
	}
	return b, err
}

// 只有对话记录允许分批消费。多读一个字节用来区分批次边界和真正的文件末尾。
func ReadAfter(path string, offset, limit int64) ([]byte, error) {
	if offset < 0 {
		return nil, fmt.Errorf("%s：无效的已读位置 %d", path, offset)
	}
	f, err := readPath(path, open)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if offset != 0 {
		info, err := f.Stat()
		if err != nil {
			return nil, err
		}
		if info.Size() < offset {
			return nil, io.ErrUnexpectedEOF
		}
		if info.Size() == offset {
			return nil, nil
		}
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return nil, err
		}
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err == nil && int64(len(b)) > limit {
		return b[:limit], io.ErrShortBuffer
	}
	return b, err
}

// 结构字段的大小写别名会写到同一处。用例表的键则是用户起的名字。
func DecodeInput(b []byte, v any) error {
	if bytes.Equal(bytes.TrimSpace(b), []byte("null")) {
		return fmt.Errorf("内容为 null")
	}
	if err := json.Unmarshal(b, v); err != nil {
		return err
	}
	_, table := v.(*map[string]string)
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var value func() error
	value = func() error {
		t, err := d.Token()
		if err != nil {
			return err
		}
		if t == nil && table {
			return fmt.Errorf("内容为 null")
		}
		if t != json.Delim('{') && t != json.Delim('[') {
			return nil
		}
		seen := map[string]bool{}
		for d.More() {
			if t == json.Delim('{') {
				k, err := d.Token()
				if err != nil {
					return err
				}
				name := k.(string)
				if !table {
					name = strings.ToUpper(name)
				}
				if seen[name] {
					return fmt.Errorf("重复的键 %q", k)
				}
				seen[name] = true
			}
			if err := value(); err != nil {
				return err
			}
		}
		_, err = d.Token()
		return err
	}
	return value()
}

// 只有确认不存在才能返回 false。
func Read(path string, v any) bool      { return present(ReadJSON(path, v)) }
func ReadInput(path string, v any) bool { return present(readJSON(path, v, true)) }
func present(err error) bool {
	if os.IsNotExist(err) {
		return false
	}
	Check(err)
	return true
}

func ReadJSON(path string, v any) error {
	_, spec := v.(*Spec)
	return readJSON(path, v, spec)
}
func readJSON(path string, v any, strict bool) error {
	b, err := ReadFile(path, 16<<20)
	if err != nil {
		return err
	}
	if strict {
		err = DecodeInput(b, v)
	} else if bytes.Equal(bytes.TrimSpace(b), []byte("null")) {
		err = fmt.Errorf("内容为 null")
	} else {
		err = json.Unmarshal(b, v)
	}
	if err != nil {
		return &os.PathError{Op: "解析", Path: path, Err: err}
	}
	return nil
}
func Mk(dir string) {
	name, inside := relative(dir)
	var err error
	if inside {
		err = dirStatus(name)
	} else {
		_, err = os.Stat(dir)
	}
	if !os.IsNotExist(err) {
		Check(err)
		return
	}
	Point("mkdir")
	if inside {
		Check(checkChange("."))
		Must(root.MkdirAll(name, 0700))
		return
	}
	if dir == Dir {
		// 只有新建任务目录才初始化流水，已有目录绝不补建。
		Must(os.MkdirAll(filepath.Dir(filepath.Clean(dir)), 0700))
		Must(os.Mkdir(dir, 0700))
		f, err := os.OpenFile(Dir+"events.jsonl", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		Must(err)
		Must(f.Close())
		return
	}
	Must(os.MkdirAll(dir, 0700))
}
func Remove(path string) {
	Point("remove")
	// 清理者仍负责收手里的进程，但已经无权删搬走或换掉的目录中的登记。
	if e := Unlink(path); !os.IsNotExist(e) && !errors.Is(e, errTaskChanged) {
		Must(e)
	}
}
func Save(path string, v any) { Put(path, JSON(v), 0600) }
func Put(path string, b []byte, mode os.FileMode) {
	Mk(filepath.Dir(path))
	if !put(path, b, mode, nil) {
		Check(fmt.Errorf("任务目录已换：%s", Dir))
	}
}

// 结论只能提交到核对过的目录。临时文件写完后再核一次，避免等同步期间换代。
func SaveIf(path string, v any, current func() bool) bool {
	return current() && put(path, JSON(v), 0600, current)
}

func put(path string, b []byte, mode os.FileMode, current func() bool) bool {
	dir, name := filepath.Dir(path), filepath.Base(path)
	var d *os.Root
	var err error
	if rel, ok := relative(dir); ok {
		Check(checkDir(rel))
		if current == nil && Instance() != "" {
			current = Current
			if !current() {
				return false
			}
		}
		d, err = root.OpenRoot(rel)
	} else {
		d, err = os.OpenRoot(dir)
	}
	if current != nil && os.IsNotExist(err) {
		return false
	}
	mustWrite(dir, err)
	defer d.Close()
	tmpPath := path + "." + Token() + ".tmp"
	tmp := filepath.Base(tmpPath)
	Point("write")
	f, err := d.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_EXCL, mode)
	mustWrite(tmpPath, err)
	defer func() {
		if tmp != "" {
			d.Remove(tmp)
		}
	}()
	syncWrite(tmpPath, f, b)
	Point("rename")
	if current != nil && !current() {
		return false
	}
	err = d.Rename(tmp, name)
	if e, ok := err.(*os.LinkError); ok {
		e.Old, e.New = tmpPath, path
	}
	Must(err)
	tmp = ""
	parent, err := d.Open(".")
	mustWrite(dir, err)
	defer parent.Close()
	mustWrite(dir, parent.Sync())
	return true
}
func Files(dir string) []string {
	names, err := List(dir)
	Must(err)
	return names
}

// 清理时即使只列出一部分，也要收掉其中能核实的组，保留列举错误。
func List(dir string) ([]string, error) {
	entries, err := readPath(Dir+dir, ReadDir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	var names []string
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) == ".json" {
			names = append(names, Dir+dir+"/"+entry.Name())
		}
	}
	return names, err
}

func Post(dir string, m Message) string {
	path := Dir + dir + Token() + ".json"
	Save(path, m)
	return path
}

func ReplyPath(request string) string {
	if filepath.Dir(request) == Dir+"in/probe" {
		return Dir + "out/probe/" + filepath.Base(request)
	}
	return Dir + "out/" + filepath.Base(request)
}

// 已判的请求沿用原来的字符串。没等到决定的只带等待原因，不能当成拒绝。
type ControlReply struct {
	Waiting string
	Reason  string `json:"-"`
}

func (r *ControlReply) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '{' {
		type pending ControlReply
		if err := json.Unmarshal(b, (*pending)(r)); err != nil {
			return err
		}
		if r.Waiting == "" {
			return errors.New("答复缺少等待原因")
		}
		return nil
	}
	return json.Unmarshal(b, &r.Reason)
}

// 父子交接时可能只差删原件。读不清原答复就保留两边，不能另判一次。
func Replied(request string) (bool, error) {
	var reply ControlReply
	err := ReadJSON(ReplyPath(request), &reply)
	if os.IsNotExist(err) {
		// 读原件和查答复之间，来问的人可能已经把两者一起取走了。
		_, err = Lstat(request)
		if os.IsNotExist(err) {
			return true, nil
		}
		return false, err
	}
	if err != nil {
		return false, err
	}
	Remove(request)
	return true, nil
}

func Reply(request string, result any) {
	Save(ReplyPath(request), result)
	Remove(request)
}

type Message struct {
	InputError string `json:",omitempty"`

	SeatGen  Generation `json:",omitempty"`
	JudgeGen Generation `json:",omitempty"`

	HookPID  int      `json:",omitempty"`
	HookBorn int64    `json:",omitempty"`
	Op       string   `json:",omitempty"`
	Args     []string `json:",omitempty"`
	Launch   int      `json:",omitempty"`
	PID      int      `json:",omitempty"`
	Session  string   `json:"session_id,omitempty"`
	Path     string   `json:"transcript_path,omitempty"`
	Prompt   string   `json:",omitempty"`
	Error    string   `json:",omitempty"`
	Turn     string   `json:"turn_id,omitempty"`
}
type Request struct {
	Session                       string     `json:",omitempty"`
	Gen                           Generation `json:",omitempty"`
	ID, Issue, Evidence, Question string
	Contract                      int
	Options                       []struct{ Key, Kind, Text, Effect string }
	Why, Recommend                string
}

func (q Request) Key() string {
	return SourceKey(q.Gen, q.Session, q.ID)
}

// 旧流水没有会话号，仍能按原来的键认出已办的输入。
func SourceKey(gen Generation, session, id string) string {
	if session == "" {
		return string(gen) + "/" + id
	}
	return string(JSON([3]string{string(gen), session, id}))
}

type SeatStart struct {
	Gen   Generation
	Phase string
	Early int
	// 重放时从接手的一刻重新等登记，不把睡眠和离线时间计入。
	Since time.Time `json:"-"`
}

const ChatLimit = 64 << 20

func ChatSize(path string) int64 {
	info, err := readPath(path, Stat)
	if os.IsNotExist(err) {
		return 0
	}
	Check(err)
	return info.Size()
}

type Cursor struct {
	ResetGen Generation `json:",omitempty"`
	Path     string
	Gen      Generation
	Offset   int64
	Line     int
	Partial  bool `json:",omitempty"`
	NoLF     bool `json:",omitempty"`
}

type Ruling struct {
	Issue, Side, Text, Original string
	Decision                    int
	Pending                     int `json:",omitempty"`
	Letter                      int
	Withdrawn                   bool `json:",omitempty"`
}

type State struct {
	PlanWarning string   `json:",omitempty"`
	HookProblem string   `json:",omitempty"`
	Rulings     []Ruling `json:",omitempty"`

	Seq        int               `json:"seq"`
	Gate       *gate.State       `json:"gate"`
	Held       []string          `json:"held"`
	Session    string            `json:"session"`
	LaunchOpen bool              `json:"launch_open"`
	Texts      map[string]string `json:"texts"`
	Line       string            `json:"line"`
	Needs      bool              `json:"needs_you"`

	// 即使状态没变也要记住决定。空串表示收下，非空是当时的拒绝原因。
	Decisions                   map[string]string
	UsedQuestions, UsedDisputes map[string]bool

	Mail                                 map[int]string
	Turns                                map[string]bool
	TurnGen                              Generation
	Chats                                map[string]Cursor
	Turn, Transcript, Thread, PlanThread string
	Knock, Rounds, Failures              int
	Opening                              bool
	End, Sent, GraceUntil                int64
	Question, Dispute                    Request
	DisputeKey                           *gate.Key `json:",omitempty"`
	Problem, Proof, Stage, Reopen        string
	Stopped, StopComplete, Cleanup       bool
	JobWarning, Mailbox                  string
	MailProof                            json.RawMessage `json:",omitempty"`
	ReleaseWarning                       string          `json:",omitempty"`
	Seats                                map[string]*SeatStart
	Redelivery                           bool
}

func (s *State) RetryCleanup() {
	if s.Cleanup {
		s.Problem, s.Cleanup = "", false
		if s.Stopped {
			s.Held = slices.DeleteFunc(s.Held, func(why string) bool { return why == "jobs" || why == "seat" })
		}
	}
}
func (s *State) Hold(why string, on bool) {
	if on == slices.Contains(s.Held, why) {
		return
	}
	if on {
		s.Held = append(s.Held, why)
		s.Gate.Pause()
		return
	}
	s.Held = slices.DeleteFunc(s.Held, func(x string) bool { return x == why })
	if len(s.Held) == 0 {
		s.Gate.Resume()
	}
}

func Events(repair bool) []byte {
	path := Dir + "events.jsonl"
	flags := os.O_RDONLY
	if repair {
		flags = os.O_RDWR
	}
	f, err := OpenFile(path, flags, 0)
	if root == nil && os.IsNotExist(err) {
		return nil
	}
	Check(err)
	defer f.Close()
	b, err := io.ReadAll(f)
	Must(err)
	n := bytes.LastIndexByte(b, '\n') + 1
	if repair && n < len(b) {
		Point("truncate")
		Must(f.Truncate(int64(n)))
	}
	return b[:n]
}
func New() *State {
	segments := Config.Segments
	if segments == 1 {
		segments = 0
	}
	return &State{
		Seats:         map[string]*SeatStart{"dev": {}, "plan": {}},
		Gate:          gate.New(segments),
		Session:       "idle",
		Held:          []string{},
		Texts:         map[string]string{},
		Mail:          map[int]string{},
		Decisions:     map[string]string{},
		UsedQuestions: map[string]bool{},
		UsedDisputes:  map[string]bool{},
		Turns:         map[string]bool{},
		Chats:         map[string]Cursor{},
	}
}
func Append(data []byte) {
	Point("event")
	path := Dir + "events.jsonl"
	f, err := OpenFile(path, os.O_WRONLY|os.O_APPEND, 0600)
	// 裁判已试算了这一步，不能把写入失败当作一次可跳过的读取失败。
	Must(err)
	syncWrite(path, f, append(data, '\n'))
}

// Root 只知道相对名，目录改过名时也不能用文件句柄上的旧路径。
func mustWrite(path string, err error) {
	if e, ok := err.(*os.PathError); ok {
		e.Path = path
	}
	Must(err)
}

func syncWrite(path string, f *os.File, b []byte) {
	_, err := f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	closed := f.Close()
	mustWrite(path, err)
	mustWrite(path, closed)
}
