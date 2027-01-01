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

	"github.com/ckanner/flywheel/internal/atlas"
	"github.com/ckanner/flywheel/internal/gate"
	"golang.org/x/sys/unix"
)

var Home, Dir, ID, Role, Self string
var Config Spec

type Client struct {
	Agent        *AgentFile `json:",omitempty"`
	NextModel    string     `json:",omitempty"`
	NextEffort   string     `json:",omitempty"`
	Door         string
	Command      []string
	Native       bool   `json:",omitempty"`
	Model        string `json:",omitempty"`
	Effort       string `json:",omitempty"`
	CaptureHooks bool   `json:",omitempty"`
	QuietPlan    bool   `json:",omitempty"`
}

// Certificate points to a single immutable receipt adopted by the judge.
type Certificate struct {
	Calls                                 int `json:",omitempty"`
	Stage, Order, Instance, Key, Dir, SHA string
	Pins                                  []string `json:",omitempty"`
}
type Spec struct {
	SignedPart                    string      `json:",omitempty"`
	FromReport                    *ReportLink `json:",omitempty"`
	Team                          *Team       `json:",omitempty"`
	Inquiry                       *Inquiry    `json:",omitempty"`
	Limits                        *Limits     `json:",omitempty"`
	Brief                         string      `json:",omitempty"`
	Order                         string      `json:",omitempty"`
	Base                          string      `json:",omitempty"`
	Main                          string      `json:",omitempty"`
	Name, Tree                    string
	Segments                      int
	Reopen, Keep                  int
	Dev, Plan                     Client
	Check, Review, Verify, Appeal []string
	MS                            struct{ Poll, Grace, Lost, Hook, Git, Rex, Judge, Seat, Run, Ready, Wake, Job, Startup, Quiet, Orphan, Refresh int }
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
	Config.MS.Quiet, Config.MS.Orphan = defaultQuietMS, defaultOrphanMS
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
func ChatBack() int64 { return 64 << 20 }

func Awake() int64 {
	var ts unix.Timespec
	Must(unix.ClockGettime(unix.CLOCK_UPTIME_RAW, &ts))
	return ts.Sec*1000 + ts.Nsec/1_000_000
}

func Stamp() (int64, string) {
	var ts unix.Timespec
	Must(unix.ClockGettime(unix.CLOCK_MONOTONIC, &ts))
	boot, err := unix.Sysctl("kern.bootsessionuuid")
	Must(err)
	return ts.Nano(), boot
}

// Moment 是（哪一次开机，那次开机以来的单调纳秒）。跨开机不比数字，靠流水里的开机先后定早晚。
type Moment struct {
	Boot string `json:",omitempty"`
	Born int64  `json:",omitempty"`
}

func (m Moment) Zero() bool { return m.Boot == "" && m.Born == 0 }

// LinePos 记录对话记录里某一行在哪个文件、第几行（从 0 数）以及行首字节位置。
type LinePos struct {
	Path   string
	Line   int
	Offset int64
}

func (p *LinePos) Before(path string, size int64) bool {
	return p != nil && p.Path == path && p.Offset < size
}

// MindItem 是挂着的一条提醒。Kind 为 start、stop、session、lost。
type MindItem struct {
	Kind string
	ID   string `json:",omitempty"`
	Text string `json:",omitempty"`
}

// LastOpen 是最后一道关里开了、还没有结束凭据的一轮。
type LastOpen struct {
	FirstKnock int      `json:",omitempty"`
	SID        string   `json:",omitempty"`
	Turn       string   `json:",omitempty"`
	When       Moment   `json:",omitempty"`
	Heard      bool     `json:",omitempty"`
	At         *LinePos `json:",omitempty"`
	Again      bool     `json:",omitempty"`
}

// StopHint is a native hook callback, before the client knows whether
// another hook has blocked this turn from ending.
type StopHint struct {
	ID, Path string
	Size     int64
	Born     Moment
}

// LastState 是最后一道关的账本。只有 Stir（醒着的钟）不随流水恢复，重起从头等 ms.quiet。
type LastState struct {
	Pending map[string]StopHint  `json:",omitempty"`
	Open    map[string]*LastOpen `json:",omitempty"`
	Over    map[string]Moment    `json:",omitempty"`
	Done    map[string]*LinePos  `json:",omitempty"`
	End     Moment               `json:",omitempty"`
	Moved   Moment               `json:",omitempty"`
	SID     string               `json:",omitempty"`
	Got     map[string]bool      `json:",omitempty"`
	Stir    int64                `json:"-"`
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
	}
	// 读取中途出错时从同一份文件的原偏移重读，不能接着半次的文件位置拼出结果。
	b, err := SystemRead(func() ([]byte, error) { return io.ReadAll(io.NewSectionReader(f, offset, limit+1)) })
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

const JSONLimit = 16 << 20

func ReadJSON(path string, v any) error {
	_, spec := v.(*Spec)
	return readJSON(path, v, spec)
}
func readJSON(path string, v any, strict bool) error {
	b, err := ReadFile(path, JSONLimit)
	if err != nil {
		return err
	}
	return decodeJSON(path, b, v, strict)
}
func decodeJSON(path string, b []byte, v any, strict bool) error {
	var err error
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
	tmpPath := path + "." + ownedToken() + ".tmp"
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
	id := Token()
	if dir == "in/probe/" {
		id = ownedToken()
	}
	path := Dir + dir + id + ".json"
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
	Sample      *Sample `json:",omitempty"`
	View        string  `json:",omitempty"`
	PlanEvent   string  `json:",omitempty"`
	Sender      Record  `json:",omitzero"`
	InputError  string  `json:",omitempty"`
	Provisional bool    `json:",omitempty"`

	SeatGen  Generation `json:",omitempty"`
	JudgeGen Generation `json:",omitempty"`
	RunGen   Generation `json:",omitempty"`

	HookPID  int      `json:",omitempty"`
	HookBorn int64    `json:",omitempty"`
	Born     int64    `json:",omitempty"`
	Boot     string   `json:",omitempty"`
	Source   string   `json:"source,omitempty"`
	ChatSize *int64   `json:",omitempty"`
	Op       string   `json:",omitempty"`
	NoteOnly bool     `json:",omitempty"`
	Args     []string `json:",omitempty"`
	Launch   int      `json:",omitempty"`
	PID      int      `json:",omitempty"`
	Session  string   `json:"session_id,omitempty"`
	Path     string   `json:"transcript_path,omitempty"`
	Prompt   string   `json:",omitempty"`
	Error    string   `json:",omitempty"`
	Turn     string   `json:"turn_id,omitempty"`
}

// FileID 是盘上某一份文件的身份（设备号、文件号、大小、修改时间）。
type FileID struct {
	Dev     uint64
	Ino     uint64
	Size    int64
	ModNano int64
}

func (f FileID) String() string {
	return fmt.Sprintf("%d:%d:%d:%d", f.Dev, f.Ino, f.Size, f.ModNano)
}

func FileIDOf(info os.FileInfo) FileID {
	st, _ := info.Sys().(*syscall.Stat_t)
	var dev, ino uint64
	if st != nil {
		dev, ino = uint64(st.Dev), uint64(st.Ino)
	}
	return FileID{Dev: dev, Ino: ino, Size: info.Size(), ModNano: info.ModTime().UnixNano()}
}

// PendingKnock 是这一轮里见过、还没验完的一声敲门。
type PendingKnock struct {
	Letter int
	Knock  int
}

type Request struct {
	Session                       string     `json:",omitempty"`
	Gen                           Generation `json:",omitempty"`
	ID, Issue, Evidence, Question string
	Contract                      int
	Options                       []struct{ Key, Kind, Text, Effect string }
	Why, Recommend                string
}

// SourceKey 为轮键（座位代、会话号、轮号）提供统一字符串格式。
func SourceKey(gen Generation, session, id string) string {
	if session == "" {
		return string(gen) + "/" + id
	}
	return string(JSON([3]string{string(gen), session, id}))
}

type SeatStart struct {
	Gen      Generation
	Phase    string
	Early    int
	Reopens  int  `json:",omitempty"`
	UserOpen bool `json:",omitempty"`
	// 重放时从接手的一刻重新等登记，不把睡眠和离线时间计入。
	Since time.Time `json:"-"`
}

const ChatLimit = 64 << 20

func OpenRead(path string) (*os.File, error) { return readPath(path, open) }

func chatStat(path string) (os.FileInfo, error) {
	f, err := OpenRead(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.Stat()
}

func ChatSize(path string) int64 {
	info, err := chatStat(path)
	if os.IsNotExist(err) {
		return 0
	}
	Check(err)
	return info.Size()
}

// 对话记录不存在时明写 0；在却读不了（或不是普通文件）则返回 nil，按坏钩子办。
func ChatSizePtr(path string) *int64 {
	info, err := chatStat(path)
	if os.IsNotExist(err) {
		var zero int64
		return &zero
	}
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	size := info.Size()
	return &size
}

type Cursor struct {
	NativeTurn string     `json:",omitempty"`
	Digest     string     `json:",omitempty"`
	ResetGen   Generation `json:",omitempty"`
	Path       string
	Gen        Generation
	Offset     int64
	Line       int
	Partial    bool `json:",omitempty"`
	NoLF       bool `json:",omitempty"`
}

type Ruling struct {
	Issue, Side, Text, Original string
	Decision                    int
	Pending                     int `json:",omitempty"`
	Letter                      int
	Withdrawn                   bool `json:",omitempty"`
}

type State struct {
	Parked       *atlas.Carry           `json:",omitempty"`
	MapHold      string                 `json:",omitempty"`
	Study        *Investigation         `json:",omitempty"`
	Rotation     *Build                 `json:",omitempty"`
	Notice       *Notice                `json:",omitempty"`
	Report       *Report                `json:",omitempty"`
	PlanPath     string                 `json:",omitempty"`
	Granted      Allowance              `json:",omitzero"`
	OpenReview   int                    `json:",omitempty"`
	NewThread    bool                   `json:",omitempty"`
	Meters       map[string]Sample      `json:",omitempty"`
	Service      *Blocked               `json:",omitempty"`
	Retrying     *Blocked               `json:",omitempty"`
	HigherLaunch int                    `json:",omitempty"`
	Plan         *PlanState             `json:",omitempty"`
	CurrentBuild *Build                 `json:",omitempty"`
	ObservedChat bool                   `json:",omitempty"`
	Public       *Publication           `json:",omitempty"`
	Shelved      int                    `json:",omitempty"`
	Delivery     *Delivery              `json:",omitempty"`
	Usage        *Usage                 `json:"usage,omitempty"`
	Reports      map[string]Certificate `json:"reports,omitempty"`
	Outputs      map[string]string      `json:"outputs,omitempty"`
	EventsBytes  int64                  `json:"events_bytes,omitempty"`
	Delivered    string                 `json:",omitempty"`
	PlanWarning  string                 `json:",omitempty"`
	HookProblem  string                 `json:",omitempty"`
	HookAsked    []string               `json:",omitempty"`
	Unread       []string               `json:",omitempty"`
	Rulings      []Ruling               `json:",omitempty"`

	Seq        int               `json:"seq"`
	Gate       *gate.State       `json:"gate"`
	Held       []string          `json:"held"`
	Session    string            `json:"session"`
	LaunchOpen bool              `json:"launch_open"`
	Texts      map[string]string `json:"texts"`
	Line       string            `json:"line"`
	Needs      bool              `json:"needs_you"`

	// 即使状态没变也要记住决定。空串表示收下，非空是当时的拒绝原因。
	Decisions                            map[string]string
	UsedFiles                            map[string]bool   `json:",omitempty"`
	QuestionFile                         *FileID           `json:",omitempty"`
	DisputeFile                          *FileID           `json:",omitempty"`
	BadFiles                             map[string]FileID `json:",omitempty"`
	Boundary                             int               `json:",omitempty"`
	HeldAt                               map[string]Moment `json:",omitempty"`
	DeferredMail                         *PendingKnock     `json:",omitempty"`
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
	BeforeCleanup                        string          `json:",omitempty"`
	TailPending                          bool            `json:",omitempty"`
	LastOrphan                           string          `json:",omitempty"`
	QueryWarning                         string          `json:",omitempty"`
	MailProof                            json.RawMessage `json:",omitempty"`
	ReleaseWarning                       string          `json:",omitempty"`
	Seats                                map[string]*SeatStart
	Redelivery                           bool
	Progressed                           map[string]bool `json:",omitempty"`
	Progress                             int             `json:",omitempty"`
	LastRetry                            string          `json:",omitempty"`
	Retries                              map[string]bool `json:",omitempty"`
	StartupLine                          string          `json:",omitempty"`
	WriteHeld                            []string        `json:",omitempty"`

	// 会话状态机（第十一版）与最后一道关的恢复字段；零值不写入旧现状 JSON。
	Boots         []string                     `json:",omitempty"`
	Base          Moment                       `json:",omitempty"`
	Last          Moment                       `json:",omitempty"`
	Prior         *Moment                      `json:",omitempty"`
	PathAt        Moment                       `json:",omitempty"`
	Paths         map[string]string            `json:",omitempty"`
	First         bool                         `json:",omitempty"`
	Esc           bool                         `json:",omitempty"`
	Just          bool                         `json:",omitempty"`
	TurnSrc       string                       `json:",omitempty"`
	TurnBorn      *Moment                      `json:",omitempty"`
	TurnAt        *LinePos                     `json:",omitempty"`
	TurnHeard     map[string]bool              `json:",omitempty"`
	TurnMore      map[string]Moment            `json:",omitempty"`
	Closed        map[string]bool              `json:",omitempty"`
	Halts         map[string]Moment            `json:",omitempty"`
	Unheard       map[string]map[string]Moment `json:",omitempty"`
	Handled       map[string]bool              `json:",omitempty"`
	Doubt         []string                     `json:",omitempty"`
	Asked         bool                         `json:",omitempty"`
	Mind          []MindItem                   `json:",omitempty"`
	Odd           map[string]bool              `json:",omitempty"`
	Stuck         bool                         `json:",omitempty"`
	OddAt         Moment                       `json:",omitempty"`
	KeyAt         Moment                       `json:",omitempty"`
	QuotaAt       Moment                       `json:",omitempty"`
	PageAt        Moment                       `json:",omitempty"`
	Isolated      bool                         `json:",omitempty"`
	View          *Snapshot                    `json:",omitempty"`
	PendingKnocks []PendingKnock               `json:",omitempty"`
	LastGate      LastState                    `json:",omitempty"`
}

func (s *State) MarkProgress(id string) {
	if id == "" || s.Progressed[id] {
		return
	}
	if s.Progressed == nil {
		s.Progressed = map[string]bool{}
	}
	s.Progressed[id] = true
	s.Progress++
	// 事情往前走了一次，各格自己重开的次数也从头数。
	for _, seat := range s.Seats {
		if seat != nil {
			seat.Reopens = 0
		}
	}
}

func (s *State) SeenRetry(id string) bool {
	return id == "" || id == s.LastRetry || s.Retries[id]
}

func (s *State) MarkRetry(id string) bool {
	if s.SeenRetry(id) {
		return false
	}
	if s.Retries == nil {
		s.Retries = map[string]bool{}
	}
	s.Retries[id] = true
	s.LastRetry = id
	return true
}

func (s *State) RetryCleanup() {
	if s.Cleanup {
		s.Problem, s.BeforeCleanup, s.Cleanup = s.BeforeCleanup, "", false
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
	var plan *PlanState
	segments := Config.Segments
	if Config.Brief != "" {
		plan = &PlanState{Phase: Chatting}
		segments = 1
	}
	if Config.SignedPart != "" {
		plan = &PlanState{Phase: PlanApproved, Signed: Config.SignedPart}
	}
	if segments == 1 {
		segments = 0
	}
	return &State{Plan: plan,
		Seats:     map[string]*SeatStart{"dev": {}, "plan": {}},
		Gate:      gate.New(segments),
		Session:   "idle",
		Held:      []string{},
		Texts:     map[string]string{},
		Mail:      map[int]string{},
		Decisions: map[string]string{},
		UsedFiles: map[string]bool{},
		Turns:     map[string]bool{},
		Chats:     map[string]Cursor{},
	}
}

// Append returns the durable line length including its newline, only after sync.
func Append(data []byte) int64 {
	Point("event")
	path := Dir + "events.jsonl"
	f, err := OpenFile(path, os.O_WRONLY|os.O_APPEND, 0600)
	// 裁判已试算了这一步，不能把写入失败当作一次可跳过的读取失败。
	Must(err)
	syncWrite(path, f, append(data, '\n'))
	return int64(len(data)) + 1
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
