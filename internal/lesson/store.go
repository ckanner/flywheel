package lesson

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"

	"golang.org/x/sys/unix"
)

type Entry struct {
	ID, State  string
	Suggestion Suggestion
}
type View struct {
	Key   string
	Model string
	Items []Entry
}
type record struct {
	Batch     Batch
	Decisions map[string]string
}
type Store struct{ Home, Scope string }

func (s Store) dir() (string, error) {
	if !validID(s.Scope) || !filepath.IsAbs(s.Home) {
		return "", errors.New("项目身份无效")
	}
	return filepath.Join(s.Home, "lessons", s.Scope), nil
}
func (s Store) root(create bool) (*os.Root, error) {
	dir, e := s.dir()
	if e != nil {
		return nil, e
	}
	if create {
		if e = os.MkdirAll(dir, 0700); e != nil {
			return nil, e
		}
	}
	for _, name := range []string{filepath.Dir(dir), dir} {
		st, err := os.Lstat(name)
		if err != nil {
			return nil, err
		}
		if !st.IsDir() {
			return nil, errors.New("经验目录不可用")
		}
	}
	return os.OpenRoot(dir)
}

func (s Store) read(root *os.Root, key string) (record, error) {
	var v record
	if !validID(key) {
		return v, errors.New("提议编号无效")
	}
	f, e := root.OpenFile(key+".json", os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if e != nil {
		return v, e
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() || st.Size() > 256<<10 {
		return v, errors.New("经验记录无效")
	}
	data, e := io.ReadAll(io.LimitReader(f, 256<<10+1))
	if e != nil || json.Unmarshal(data, &v) != nil || v.Batch.Source.Scope != s.Scope || v.Batch.Source.Key() != key || v.Batch.Check() != nil || v.Decisions == nil {
		return record{}, errors.New("经验与来源不符")
	}
	raw, _ := json.Marshal(v)
	if !bytes.Equal(raw, data) {
		return record{}, errors.New("经验记录有变")
	}
	known := 0
	for i := range v.Batch.Items {
		if value, ok := v.Decisions[v.Batch.ID(i)]; ok {
			if !slices.Contains([]string{"accepted", "rejected", "forgotten"}, value) {
				return record{}, errors.New("经验决定无效")
			}
			known++
		}
	}
	if known != len(v.Decisions) {
		return record{}, errors.New("经验决定来自另一版")
	}
	return v, nil
}
func (v record) view() View {
	w := View{Key: v.Batch.Key(), Model: v.Batch.Model, Items: []Entry{}}
	for i, x := range v.Batch.Items {
		id := v.Batch.ID(i)
		status := v.Decisions[id]
		if status == "" {
			status = "pending"
		}
		w.Items = append(w.Items, Entry{id, status, x})
	}
	return w
}
func (s Store) Inspect(src Source) (View, error) {
	if s.Scope != src.Scope {
		return View{}, errors.New("项目不同")
	}
	root, e := s.root(false)
	if os.IsNotExist(e) {
		return View{}, nil
	}
	if e != nil {
		return View{}, e
	}
	defer root.Close()
	v, e := s.read(root, src.Key())
	if os.IsNotExist(e) {
		return View{}, nil
	}
	if e != nil {
		return View{}, e
	}
	return v.view(), nil
}
func (s Store) Save(batch Batch) (View, error) {
	if err := batch.Check(); err != nil {
		return View{}, err
	}
	return s.update(batch.Source, &batch, "", "")
}
func (s Store) Choose(src Source, id, action string) (View, error) {
	return s.update(src, nil, id, action)
}
func (s Store) update(src Source, draft *Batch, id, action string) (View, error) {
	if s.Scope != src.Scope {
		return View{}, errors.New("项目不同")
	}
	root, e := s.root(draft != nil)
	if e != nil {
		return View{}, e
	}
	defer root.Close()
	lock, e := root.OpenFile(".lock", os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0600)
	if e != nil {
		return View{}, e
	}
	defer lock.Close()
	if st, err := lock.Stat(); err != nil || !st.Mode().IsRegular() {
		return View{}, errors.New("不能锁定经验目录")
	}
	if e = unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); e != nil {
		return View{}, errors.New("经验正在更新，请刷新")
	}
	v, e := s.read(root, src.Key())
	if draft != nil {
		if e == nil {
			return v.view(), nil
		}
		if !os.IsNotExist(e) {
			return View{}, e
		}
		v = record{*draft, map[string]string{}}
	} else {
		if e != nil {
			return View{}, e
		}
		var next string
		switch action {
		case "accept":
			next = "accepted"
		case "reject":
			next = "rejected"
		case "forget":
			next = "forgotten"
		default:
			return View{}, errors.New("未知经验操作")
		}
		if !validID(id) || !slices.ContainsFunc(v.view().Items, func(x Entry) bool { return x.ID == id }) {
			return View{}, errors.New("请核对最新经验")
		}
		old := v.Decisions[id]
		if old == next {
			return v.view(), nil
		}
		if next == "forgotten" && old != "accepted" || next != "forgotten" && old != "" {
			return View{}, errors.New("这一条已经有别的决定")
		}
		v.Decisions[id] = next
	}
	raw, e := json.Marshal(v)
	if e != nil {
		return View{}, e
	}
	var salt [16]byte
	if _, e = rand.Read(salt[:]); e != nil {
		return View{}, e
	}
	name := ".save-" + hex.EncodeToString(salt[:])
	f, e := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return View{}, e
	}
	defer root.Remove(name)
	_, e = f.Write(raw)
	if e == nil {
		e = f.Sync()
	}
	if e = errors.Join(e, f.Close()); e != nil {
		return View{}, e
	}
	if e = root.Rename(name, src.Key()+".json"); e != nil {
		return View{}, e
	}
	dir, e := root.Open(".")
	if e != nil {
		return View{}, e
	}
	defer dir.Close()
	return v.view(), dir.Sync()
}

// Only approved advice ever reaches a new task. No transcript, excerpt,
// author, task ID or model explanation is inherited. Order is deterministic.
func (s Store) Active() ([]Advice, error) {
	root, e := s.root(false)
	if os.IsNotExist(e) {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	defer root.Close()
	entries, e := root.Open(".")
	if e != nil {
		return nil, e
	}
	defer entries.Close()
	names, e := entries.Readdirnames(-1)
	if e != nil {
		return nil, e
	}
	slices.Sort(names)
	var result []Advice
	seen := map[Advice]bool{}
	for _, name := range names {
		if filepath.Ext(name) != ".json" {
			continue
		}
		v, e := s.read(root, name[:len(name)-5])
		if e != nil {
			return nil, e
		}
		for i, x := range v.Batch.Items {
			pair := Advice{x.When, x.Practice}
			if v.Decisions[v.Batch.ID(i)] == "accepted" && !seen[pair] {
				result = append(result, pair)
				seen[pair] = true
			}
		}
	}
	return result, nil
}
