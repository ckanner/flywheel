// Package gate 根据当前状态决定下一步。调用方负责执行动作和保存状态。
package gate

import (
	"slices"
	"strconv"
)

type Item struct{ Kind, ID string }
type Key struct {
	Segment     int
	Code, Table string
	Contract    int
}
type Letter struct {
	ID          int
	Items       []Item
	Key         Key
	Launch      int
	State       string
	Knock       int
	Knocks      []int
	Used        []int
	Turn        string
	Turns       []string
	Tries, Lost int
}
type Wait struct {
	Kind string
	ID   int
	Arg  string
	Key  *Key
}
type Result struct {
	Key         Key
	Stage       string
	Fails, Open []string
	Judged      bool
}
type Check struct {
	N   int
	Key Key
}
type Base struct{ Checks, Left, Closed []string } // Checks 为 nil 表示还没有可比的上一轮
type State struct {
	Meters                              map[string]Meter `json:",omitempty"`
	Readings                            []Reading        `json:",omitempty"`
	Paused, Quota, Done                 bool
	Wait                                *Wait
	Segments, Segment, Contract, Launch int
	Todo                                []Item
	Letter                              *Letter
	Last                                *Result
	Check                               *Check
	Open, Fails                         []string
	Base                                Base
	Upgraded                            bool
	Rework                              map[string]*Key
	Ruled                               []string
	N                                   int
}
type Seen struct {
	NoUpgrade   bool
	Code, Table string
	Session     string
	Question    *Question
	Dispute     *Dispute
	Receipt     func(letter int) bool
	Lost        bool
}
type Question struct{ Contract int }
type Dispute struct {
	Issue, Proof string
	Contract     int
}

func New(segments int) *State {
	return &State{Segments: segments, Segment: 1, Contract: 1, Launch: 1,
		Todo: []Item{{"start", "1"}}, Rework: make(map[string]*Key),
		Open: []string{}, Fails: []string{}, Ruled: []string{}, Base: emptyBase()}
}
func emptyBase() Base           { return Base{nil, []string{}, []string{}} }
func (s *State) num() int       { s.N++; return s.N }
func (s *State) key(w Seen) Key { return Key{s.Segment, w.Code, w.Table, s.Contract} }
func union(a, b []string) []string {
	v := append(append([]string{}, a...), b...)
	slices.Sort(v)
	return slices.Compact(v)
}
func minus(a, b []string) []string {
	return slices.DeleteFunc(slices.Clone(a), func(p string) bool { return slices.Contains(b, p) })
}
func (s *State) add(i Item) {
	if !slices.Contains(s.Todo, i) {
		s.Todo = append(s.Todo, i)
	}
}
func (i Item) issue() bool { return i.Kind == "fix" || i.Kind == "ruled" }
func (s *State) item(p string) Item {
	if slices.Contains(s.Ruled, p) {
		return Item{"ruled", p}
	}
	return Item{"fix", p}
}
func (s *State) tell(problems []string) {
	for _, p := range problems {
		s.add(s.item(p))
	}
}
func (s *State) retag() {
	for n, i := range s.Todo {
		if i.issue() {
			s.Todo[n] = s.item(i.ID)
		}
	}
}
func (s *State) ask(kind, arg string) string {
	s.Check, s.Wait = nil, &Wait{Kind: kind, ID: s.num(), Arg: arg}
	return "ask"
}

// Step 按表中顺序走一次。即使返回空串，也可能已收回执或作废旧信。
func (s *State) Step(w Seen) string {
	if s.Done {
		return ""
	}
	s.readReceipt(w)
	l, k := s.Letter, s.key(w)
	waiting := s.Paused || s.Quota || s.Wait != nil
	same := l != nil && l.Launch == s.Launch && slices.Equal(l.Items, s.Todo)
	// 0–2 作废和撤页在等待期间也要做。
	// A timed-out notification can still be queued when the second
	// unanswered turn ends. Check its receipt first, then retire the
	// letter before any late notification can offer a third attempt.
	if l != nil && (l.State == "knocked" || l.State == "new") && (waiting || !same || l.Key != k ||
		w.Session != "busy" && l.Tries >= 2) {
		l.State = "void"
	}
	if s.Wait != nil && s.Wait.Kind == "deliver" && *s.Wait.Key != k {
		s.Wait = nil
		return "unpage"
	}
	if waiting || w.Session == "busy" || w.Session == "grace" {
		return ""
	}
	// 3、4 提问和申诉都认原信的约定版本。
	if q := w.Question; q != nil {
		if q.Contract != s.Contract {
			return "drop"
		}
		return s.ask("question", "")
	}
	if d := w.Dispute; d != nil {
		if d.Contract != s.Contract || !slices.Contains(s.Open, d.Issue) || slices.Contains(s.Ruled, d.Issue) || d.Proof == "不成立" {
			if l != nil && l.State == "new" {
				l.Tries++
			}
			return "reject"
		}
		if d.Proof == "核对不了" {
			return s.ask("dispute", d.Issue)
		}
		s.ask("appeal", d.Issue)
		return "appeal"
	}
	// 5、6 未确认丢失就不重敲。同一批待办换信时继承次数。
	if l != nil && l.State == "knocked" {
		if !w.Lost {
			return ""
		}
		l.State, l.Lost = "new", l.Lost+1
		if l.Lost >= 3 {
			return s.ask("stuck", "nodoor")
		}
	}
	if len(s.Todo) > 0 {
		if same && l.Tries >= 2 {
			return s.ask("stuck", "noreceipt")
		}
		if !same || l.State != "new" || l.Key != k {
			s.Letter = &Letter{ID: s.num(), Items: slices.Clone(s.Todo), Launch: s.Launch, Key: k}
			if same {
				s.Letter.Tries, s.Letter.Lost = l.Tries, l.Lost
			}
			if l != nil && l.State != "done" {
				l.State = "void"
			}
		}
		s.Letter.State, s.Letter.Knock = "knocked", s.num()
		s.Letter.Knocks = append(s.Letter.Knocks, s.Letter.Knock)
		return "knock"
	}
	// 7 只认最近完成的一次。
	if s.Check != nil && s.Check.Key != k {
		s.Check = nil
	}
	r := s.Last
	if r == nil || r.Key != k {
		if s.Check != nil {
			return ""
		}
		s.Check = &Check{s.num(), k}
		return "check"
	}
	// 8、9 同一结果只更新一次比较基准。
	if r.Stage != "pass" {
		stuck := r.Judged || s.noBetter(r)
		r.Judged = true
		s.tell(union(r.Fails, r.Open))
		if !stuck {
			return "return"
		}
		if w.NoUpgrade {
			return s.ask("stuck", "noprogress")
		}
		if s.Upgraded {
			return s.ask("stuck", "noprogress")
		}
		s.Upgraded = true
		s.fresh()
		return "upgrade"
	}
	// 10 最后一段之后还要在原会话做一次整体检查。
	s.cleared()
	s.Open, s.Fails, s.Ruled = []string{}, []string{}, []string{}
	if s.Segment <= s.Segments {
		s.Meters, s.Readings = nil, nil
		s.Segment, s.Base, s.Upgraded = s.Segment+1, emptyBase(), false
		if s.Segment <= s.Segments {
			s.Launch++
			s.add(Item{"start", strconv.Itoa(s.Segment)})
		}
		return "segment"
	}
	s.Base = Base{nil, []string{}, union(s.Base.Left, s.Base.Closed)}
	s.Wait = &Wait{Kind: "deliver", ID: s.num(), Key: &k}
	return "deliver"
}
func (s *State) fresh() { s.Launch++; s.tell(union(s.Open, s.Fails)) }
func (s *State) noBetter(r *Result) bool {
	b := s.Base
	if r.Stage == "checks" {
		s.Fails, s.Base.Checks = slices.Clone(r.Fails), slices.Clone(r.Fails)
		better, back := s.measure(b.Checks)
		if back {
			return true
		}
		if better {
			return false
		}
		return b.Checks != nil && len(minus(b.Checks, r.Fails)) == 0
	}
	s.cleared()
	s.Fails, s.Open = []string{}, slices.Clone(r.Open)
	s.Ruled = slices.DeleteFunc(s.Ruled, func(p string) bool { return !slices.Contains(s.Open, p) })
	gone := minus(b.Left, r.Open)
	s.Base = Base{nil, slices.Clone(r.Open), minus(union(b.Closed, gone), r.Open)}
	return len(b.Left) > 0 && len(gone) == 0 || len(minus(b.Closed, r.Open)) < len(b.Closed)
}

func (w Seen) received(id int) bool { return w.Receipt != nil && w.Receipt(id) }
func (s *State) readReceipt(w Seen) {
	l := s.Letter
	active := l != nil && (l.State == "knocked" || l.State == "received" || l.State == "new")
	if !active || w.Session == "busy" || !w.received(l.ID) {
		return
	}
	l.State, l.Tries, l.Lost = "done", 0, 0
	// 裁定可能在办信期间改变，意见仍按编号销账。
	s.Todo = slices.DeleteFunc(s.Todo, func(i Item) bool {
		return slices.ContainsFunc(l.Items, func(j Item) bool {
			return i == j || i.issue() && j.issue() && i.ID == j.ID
		})
	})
}
func (s *State) TurnStarted(turn string, letter, knock int) {
	l := s.Letter
	if l == nil || l.ID != letter || (l.State != "knocked" && l.State != "new") {
		return
	}
	if !slices.Contains(l.Knocks, knock) || slices.Contains(l.Turns, turn) {
		return
	}
	l.State, l.Turn, l.Lost = "received", turn, 0
	l.Turns = append(l.Turns, turn)
	l.Used = append(l.Used, knock)
}
func (s *State) TurnStopped(turn string, excused bool, w Seen) {
	if l := s.Letter; l != nil && l.State == "received" && l.Turn == turn {
		l.State = "new"
		if !slices.Contains(l.Used, l.Knock) {
			l.State = "knocked" // 迟到的那一轮停了，最新一次敲门还在路上。
		}
		if !excused && !w.received(l.ID) {
			l.Tries++
		}
	}
}
func (s *State) CheckDone(n int, stage string, fails, open []string) {
	if c := s.Check; c != nil && c.N == n {
		s.Check = nil
		s.Readings = nil
		s.Last = &Result{c.Key, stage, union(nil, fails), union(nil, open), false}
	}
}
func (s *State) drop(p string) {
	for _, group := range []*[]string{&s.Open, &s.Base.Left, &s.Base.Closed, &s.Ruled} {
		*group = minus(*group, []string{p})
	}
	s.Todo = slices.DeleteFunc(s.Todo, func(i Item) bool { return i.issue() && i.ID == p })
}
func (s *State) withdraw(p string) {
	s.drop(p)
	if r := s.Last; r != nil && slices.Contains(r.Open, p) {
		r.Open = minus(r.Open, []string{p})
		if len(r.Open) == 0 {
			s.Last = nil
		}
	}
}
func (s *State) AppealReply(n int, kept bool, w Seen) {
	if a := s.Wait; a != nil && a.Kind == "appeal" && a.ID == n {
		s.Wait = nil
		if kept {
			s.Wait = &Wait{Kind: "dispute", ID: s.num(), Arg: a.Arg}
		} else {
			s.withdraw(a.Arg)
		}
	}
}
func (s *State) QuotaOut()  { s.Quota, s.Check = true, nil }
func (s *State) QuotaBack() { s.Quota = false }
func (s *State) Pause()     { s.Paused, s.Check = true, nil }
func (s *State) Resume() {
	s.Paused = false
	if s.Wait != nil && s.Wait.Kind == "question" {
		s.Wait = &Wait{Kind: "question", ID: s.num()}
	}
}
func (s *State) Restart() {
	s.Check = nil
	if a := s.Wait; a != nil && a.Kind == "appeal" {
		s.Wait = &Wait{Kind: "appeal", ID: s.num(), Arg: a.Arg}
	}
}

func (s *State) reset() {
	s.Meters, s.Readings = nil, nil
	s.Base, s.Upgraded = emptyBase(), false
	if l := s.Letter; l != nil {
		l.Tries, l.Lost = 0, 0
	}
}
func (s *State) newVersion() {
	s.reset()
	s.Contract++
	s.Ruled, s.Wait = []string{}, nil
	s.retag()
}
func (s *State) ContractChanged(dropped []string, w Seen) {
	s.newVersion()
	s.Check = nil
	s.add(Item{"contract", strconv.Itoa(s.Contract)})
	for _, p := range dropped {
		s.drop(p)
	}
}
func (s *State) accepts(id int, kind string) bool {
	return !s.Paused && s.Wait != nil && s.Wait.ID == id && s.Wait.Kind == kind
}
func (s *State) Answer(question int, how string, w Seen) bool {
	if !s.accepts(question, "question") {
		return false
	}
	if how == "hold" {
		s.Pause()
	} else {
		s.newVersion()
		s.add(Item{"answer", strconv.Itoa(question)})
	}
	return true
}
func (s *State) Unstick(question int, how, word string, w Seen) bool {
	if !s.accepts(question, "stuck") && !s.accepts(question, "dispute") {
		return false
	}
	a := s.Wait
	s.Wait = nil
	s.reset()
	if a.Kind == "dispute" {
		if how == "dev" {
			s.withdraw(a.Arg)
		} else {
			s.Ruled = union(s.Ruled, []string{a.Arg})
			s.retag()
			s.add(s.item(a.Arg))
		}
		return true
	}
	if how == "fresh" {
		s.fresh()
	}
	s.add(Item{"word", word})
	return true
}
func (s *State) onPage(page int, w Seen) bool {
	return s.accepts(page, "deliver") && *s.Wait.Key == s.key(w)
}
func (s *State) Ack(page int, rework string, w Seen) bool {
	if !s.onPage(page, w) {
		return false
	}
	s.Rework[rework] = new(s.key(w))
	return true
}
func (s *State) AskRework(page int, rework string, w Seen) bool {
	if !s.onPage(page, w) {
		return false
	}
	s.Wait, s.Rework[rework] = nil, nil
	s.reset()
	s.add(Item{"rework", rework})
	return true
}

// Repage binds a fresh confirmation to the integrated version. Keep the
// worktree key for invalidation when the developer edits it again.
func (s *State) Repage(page int, w Seen) bool {
	if !s.onPage(page, w) {
		return false
	}
	for id := range s.Rework {
		s.Rework[id] = nil
	}
	s.Wait.ID = s.num()
	return true
}
func (s *State) Merge(page int, w Seen) bool {
	if !s.onPage(page, w) {
		return false
	}
	for _, k := range s.Rework {
		if k == nil || *k != s.key(w) {
			return false
		}
	}
	s.Wait, s.Done = nil, true
	return true
}
