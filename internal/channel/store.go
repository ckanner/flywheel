// Package channel is the durable hand-off from authenticated transports to
// supervised tasks. A successful Receive means the bytes can be recovered
// locally, even if there is no task process yet.
package channel

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/report"
	"github.com/ckanner/flywheel/internal/sre"
	"github.com/ckanner/flywheel/internal/task"
)

const (
	Alert  = "episode.event"
	Thread = "thread.reply"
	Issue  = "github.issue"
	Chat   = "lark.message"
)

type Frame struct {
	Type, Boot, ID, Identity, Kind, Chat, Root, Actor string
	ThreadID                                          string `json:",omitempty"`
	Seq, Latest                                       int64
	Eligible, Resolved                                bool
	Payload                                           json.RawMessage `json:",omitempty"`
}
type Cursor struct {
	Boot         string
	Seq, Missing int64
}
type Entry struct {
	Key, Topic, Task, Status, Digest string
	Order                            int64
}
type Launch struct {
	Task, Repo, Source, Initial string
	Build                       bool
}
type Route struct {
	Returning *Reply          `json:",omitempty"`
	Bodies    map[string]bool `json:",omitempty"`
	Launch
	Topic, AlertID, Chat, Root, First, Account, Worker, Instance string
	Lease                                                        sre.Lease `json:",omitzero"`
	RenewAt                                                      int64     `json:",omitempty"`
	Started, Lost, Completed                                     bool
	ExtraRoots                                                   []string          `json:",omitempty"`
	Threads                                                      map[string]string `json:",omitempty"`
	ThreadID                                                     string            `json:",omitempty"`
	Pending                                                      *Submission       `json:",omitempty"`
	Prior                                                        *Conclusion       `json:",omitempty"`
	Last, Sent, Problem, SentWire                                string
	Seen                                                         map[string]bool `json:",omitempty"`
}
type index struct {
	Since    map[string]Watermark `json:",omitempty"`
	Version  int
	Cursor   Cursor
	Received int64
	Queue    []Entry
	Seen     map[string]Entry
	Routes   map[string]Route
	Anchors  map[string]string `json:",omitempty"`
}
type Store struct {
	root string
	mu   sync.Mutex
	// Test a crash after saving the complete frame but before acknowledging.
	beforeCursor func() error
}

func sum(v any) string { return agreement.Digest(string(task.JSON(v))) }
func Open(home, transport string) (*Store, error) {
	if !filepath.IsAbs(home) || !slices.Contains([]string{"hub", "lark"}, transport) {
		return nil, errors.New("渠道目录不正确")
	}
	root := filepath.Join(home, "inbound", transport)
	if e := os.MkdirAll(filepath.Join(root, "events"), 0700); e != nil {
		return nil, e
	}
	s := &Store{root: root}
	_, e := s.load()
	return s, e
}
func (s *Store) load() (index, error) {
	var v index
	b, e := evidence.Read(s.root, "index.json", 64<<20)
	if os.IsNotExist(e) {
		return index{Version: 1, Seen: map[string]Entry{}, Routes: map[string]Route{}}, nil
	}
	if e != nil {
		return v, e
	}
	if task.DecodeInput(b, &v) != nil || v.Version != 1 || v.Seen == nil || v.Routes == nil || v.Received < 0 || v.Cursor.Seq < 0 {
		return v, errors.New("渠道记录损坏，保留原件，未重新认领")
	}
	return v, nil
}
func durable(dir, name string, b []byte) error {
	f, e := os.CreateTemp(dir, ".incoming-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	_, e = f.Write(b)
	if e = errors.Join(e, f.Sync(), f.Close()); e != nil {
		return e
	}
	if e = os.Rename(f.Name(), filepath.Join(dir, name)); e != nil {
		return e
	}
	d, e := os.Open(dir)
	if e != nil {
		return e
	}
	defer d.Close()
	return d.Sync()
}
func (s *Store) edit(fn func(*index) (bool, error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, e := s.load()
	if e != nil {
		return e
	}
	changed, e := fn(&v)
	if !changed || e != nil {
		return e
	}
	b := task.JSON(v)
	if len(b) > 64<<20 {
		return errors.New("渠道索引已满，请先归档")
	}
	return durable(s.root, "index.json", b)
}
func (s *Store) snapshot() (index, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.load()
}
func (s *Store) Position() (Cursor, error) {
	v, e := s.snapshot()
	return v.Cursor, e
}

type Status struct {
	Cursor                        Cursor
	Received                      int64
	Pending, Tasks, Waiting, Lost int
}

func (s *Store) Status() (Status, error) {
	v, e := s.snapshot()
	st := Status{Cursor: v.Cursor, Received: v.Received, Pending: len(v.Queue)}
	for _, r := range v.Routes {
		if r.Started {
			st.Tasks++
		}
		if r.Lost {
			st.Lost++
		} else if r.Problem != "" {
			st.Waiting++
		}
	}
	return st, e
}
func (f Frame) key() string { return sum([]string{f.Type, f.ID, f.Identity}) }
func (f Frame) topic() string {
	switch f.Type {
	case Thread, Alert:
		return "alert/" + f.ID
	case Issue:
		return "issue/" + strings.ToLower(f.ID)
	case Chat:
		return "chat/" + f.Chat + "/" + f.Root
	}
	return "other/" + f.Type
}
func incomingString(v string) bool {
	return len(v) <= 2048 && strings.TrimSpace(v) != "" && !strings.ContainsAny(v, "\x00\r\n") && report.Clean(v) == v
}
func (s *Store) receive(v *index, f Frame) error {
	if !incomingString(f.Identity) || !incomingString(f.ID) || len(f.Payload) > 1<<20 || len(f.Payload) == 0 || !json.Valid(f.Payload) {
		return errors.New("事件缺少稳定编号或完整内容")
	}
	key := f.key()
	if _, seen := v.Seen[key]; seen {
		return nil
	}
	b := task.JSON(f)
	if report.Clean(string(b)) != string(b) {
		return errors.New("渠道材料可能有敏感内容，尚未确认接收")
	}
	if err := durable(filepath.Join(s.root, "events"), key+".json", b); err != nil {
		return err
	}
	if s.beforeCursor != nil {
		if e := s.beforeCursor(); e != nil {
			return e
		}
	}
	v.Received++
	p := Entry{Key: key, Topic: f.topic(), Order: v.Received, Status: "received", Digest: sum(f)}
	if current, ok := v.Routes[p.Topic]; ok {
		p.Task = current.Task
	}
	v.Seen[key] = p
	v.Queue = append(v.Queue, p)
	return nil
}

func decodeFrame(line []byte, f *Frame) error {
	if len(line) > 2<<20 || task.DecodeInput(line, f) != nil || !incomingString(f.Boot) || !incomingString(f.Type) {
		return errors.New("不完整的渠道帧")
	}
	return nil
}

// Only a hello switches epochs. A repeated delivery after a hub restart
// advances the new epoch without opening a duplicate investigation.
func (s *Store) Receive(line []byte) error {
	var f Frame
	if e := decodeFrame(line, &f); e != nil {
		return e
	}
	return s.edit(func(v *index) (bool, error) {
		c := &v.Cursor
		if f.Type == "hello" {
			if f.Boot == c.Boot {
				return false, nil
			}
			c.Boot, c.Seq = f.Boot, 0
			return true, nil
		}
		if c.Boot != f.Boot || f.Seq < 1 {
			return false, errors.New("事件不属于当前连接，重新补收")
		}
		if f.Seq <= c.Seq {
			return false, nil
		}
		if f.Seq > c.Seq+1 {
			c.Missing += f.Seq - c.Seq - 1
		}
		switch f.Type {
		case Alert, Issue, Thread:
			// A reply can arrive before its task starts. Resolve a missing
			// episode ID only from a unique, durable card in this chat.
			if f.Type == Alert {
				if x, e := f.episode(); e == nil {
					if v.Anchors == nil {
						v.Anchors = make(map[string]string)
					}
					for _, id := range append(x.RepeatCardMessageIDs, x.CardMessageID) {
						if !incomingString(id) {
							continue
						}
						k := sum([]string{f.Chat, id})
						if prev, ok := v.Anchors[k]; !ok || prev == f.ID {
							v.Anchors[k] = f.ID
						} else {
							v.Anchors[k] = ""
						}
					}
				}
			} else if f.Type == Thread && f.ID == "" {
				f.ID = v.Anchors[sum([]string{f.Chat, f.Root})]
			}
			if f.Type != Thread || f.ID != "" {
				if e := s.receive(v, f); e != nil {
					return false, e
				}
			}
		}
		c.Seq = f.Seq
		return true, nil
	})
}
func (s *Store) ReceiveChat(f Frame) error {
	if f.Type != Chat || !incomingString(f.Chat) || !incomingString(f.Root) || !incomingString(f.Actor) {
		return errors.New("无法核对消息来源")
	}
	return s.edit(func(v *index) (bool, error) {
		if _, seen := v.Seen[f.key()]; seen {
			return false, nil
		}
		return true, s.receive(v, f)
	})
}
func (s *Store) frame(p Entry) (Frame, error) {
	var f Frame
	if len(p.Key) != 64 || !filepath.IsLocal(p.Key) || filepath.Base(p.Key) != p.Key {
		return f, errors.New("事件编号无效")
	}
	b, e := evidence.Read(s.root, filepath.Join("events", p.Key+".json"), 2<<20)
	if e != nil {
		return f, e
	}
	if task.DecodeInput(b, &f) != nil || f.key() != p.Key || sum(f) != p.Digest || f.topic() != p.Topic || !bytes.Equal(bytes.TrimSpace(b), task.JSON(f)) {
		return Frame{}, errors.New("事件归属无法核对")
	}
	return f, nil
}
func (s *Store) record(p Entry, r *Route, done string) error {
	return s.edit(func(v *index) (bool, error) {
		if r != nil {
			old, ok := v.Routes[r.Topic]
			if ok && (old.Task != r.Task || old.Initial != r.Initial || old.Lost && !r.Lost) {
				return false, errors.New("任务归属有变化")
			}
			v.Routes[r.Topic] = *r
		}
		if p.Key == "" {
			return r != nil, nil
		}
		i := slices.IndexFunc(v.Queue, func(x Entry) bool { return x.Key == p.Key })
		if i < 0 || v.Queue[i].Topic != p.Topic || r != nil && p.Topic != r.Topic {
			return false, errors.New("事件已处理或归属改变")
		}
		if r != nil {
			p.Task = r.Task
		}
		if done != "" {
			p.Status = done
			v.Queue = slices.Delete(v.Queue, i, i+1)
		} else {
			v.Queue[i] = p
		}
		v.Seen[p.Key] = p
		return true, nil
	})
}
func (s *Store) Task(f Frame) (Entry, error) {
	v, e := s.snapshot()
	if e != nil {
		return Entry{}, e
	}
	p, ok := v.Seen[f.key()]
	if !ok {
		return Entry{}, os.ErrNotExist
	}
	return p, nil
}
func identity(prefix, id string) string { return prefix + agreement.Digest(id)[:20] }

type Problem struct{ Task, What string }

func (p Problem) Error() string {
	if p.Task == "" {
		return p.What
	}
	return p.Task + " · " + p.What
}
func retryAfter(failures int) time.Duration { return time.Second << min(6, max(0, failures-1)) }
