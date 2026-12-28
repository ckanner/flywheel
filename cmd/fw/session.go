package main

import (
	"cmp"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/task"
)

// 时刻比较只留这一处：同一次开机比数字；不同开机不比数字，旧开机一律更早。
// 两次都没进过流水的开机返回 0，由排收件的调用方用文件名兜底。
func compareMoment(a, b task.Moment, boots []string) int {
	if a.Boot == b.Boot {
		return cmp.Compare(a.Born, b.Born)
	}
	if a.Boot == "" {
		return -1
	}
	if b.Boot == "" {
		return 1
	}
	ia, ib := slices.Index(boots, a.Boot), slices.Index(boots, b.Boot)
	switch {
	case ia >= 0 && ib >= 0:
		return cmp.Compare(ia, ib)
	case ia >= 0:
		return -1
	case ib >= 0:
		return 1
	default:
		return 0
	}
}

func recordBoot(boots *[]string, boot string) {
	if boot != "" && !slices.Contains(*boots, boot) {
		*boots = append(*boots, boot)
	}
}

func laterMoment(a, b task.Moment, boots []string) task.Moment {
	if compareMoment(a, b, boots) >= 0 {
		return a
	}
	return b
}

// “是不是同一份记录”只留这一个函数，只答是不是，不答从哪儿读起。
// 元数据只决定是否要重读，不用它代替内容。
type chatKind int

const (
	chatNew     chatKind = iota // 没读过：新的一份
	chatSame                    // 读过，且没有变短/消失：同一份
	chatChanged                 // 读过，现在比读到的位置短，或消息说见过这么长盘上却没有
	chatMissing                 // 读过，现在文件没有了
)

func chatIdentity(path string, chats map[string]task.Cursor, exists bool, size, seenLen int64, digest ...string) chatKind {
	c, ok := chats[path]
	if !ok || (c.Offset == 0 && c.Line == 0 && !c.NoLF && !c.Partial) {
		if seenLen > 0 && !exists {
			return chatChanged
		}
		return chatNew
	}
	if !exists {
		return chatMissing
	}
	if size < c.Offset || size < seenLen || len(digest) > 0 && c.Digest != "" && c.Digest != digest[0] {
		return chatChanged
	}
	return chatSame
}

type chatSwitchKind int

const (
	chatStay    chatSwitchKind = iota // 没换，或同会话换到读过的
	chatSameNew                       // 同会话干着干着换到没读过的（first=false）
	chatSwitch                        // 换会话、resume，或 first=true 换到没读过的
	chatFresh                         // startup / clear：没有历史
)

// chatStartOffset 照 docs/files.md 第二张表答“从哪儿读起”。
func chatStartOffset(kind chatSwitchKind, cur, msgLen int64) int64 {
	switch kind {
	case chatFresh, chatSameNew:
		return 0
	case chatSwitch:
		return max(msgLen, cur)
	default:
		return cur
	}
}

// changeSource（表 3.2）只管启动号变化：隔离、提交分界、起新客户端、解除隔离。
type changeInput struct {
	Launch      int
	Target      int
	Boundary    int
	OldGroupOff bool
	HasProof    bool
	Blind       bool
	NewSeatUp   bool
	Paused      bool
}

type changeAction int

const (
	changeHold      changeAction = iota // 保持
	changeWaitGroup                     // 继续隔离
	changeNeedProof                     // 缺系统读取证据
	changeCommit                        // 提交分界
	changeStartNew                      // 允许启动新客户端
	changeLift                          // 解除隔离
)

func changeSource(in changeInput) changeAction {
	if in.Target <= in.Launch && in.Boundary < in.Target {
		return changeHold
	}
	if in.NewSeatUp && in.Boundary >= in.Target {
		return changeLift
	}
	if !in.OldGroupOff {
		return changeWaitGroup
	}
	if in.Boundary < in.Target {
		if in.Blind || !in.HasProof {
			return changeNeedProof
		}
		return changeCommit
	}
	if in.Paused {
		return changeWaitGroup
	}
	return changeStartNew
}

// 收不回来的事只有这一份单子：换启动号、摆交付页，以及交付页上的决定。
func isIrreversibleOp(op string) bool {
	return op == "merge" || op == "ack" || op == "rework" || publishOp(op) || op == "shelve" || op == "unshelve"
}

func gatePreview(g *gate.State, w gate.Seen) (string, bool) {
	var copyState gate.State
	task.Must(json.Unmarshal(task.JSON(g), &copyState))
	action := copyState.Step(w)
	return action, action == "deliver" || copyState.Launch != g.Launch
}

func sessionProjection(s *task.State) string {
	if s.Turn != "" {
		if s.End != 0 {
			return "grace"
		}
		return "busy"
	}
	if s.Esc {
		return "grace"
	}
	return "idle"
}

func sessionAsks(s *task.State) []string {
	out := slices.Clone(s.Doubt)
	return append(out, lastAsks(&s.LastGate)...)
}

func heldBack(s *task.State, quiet bool) (blocked, ask bool, lack string) {
	if len(s.Doubt) > 0 {
		return true, true, "坏开始"
	}
	if len(s.Unheard) > 0 {
		return true, false, "没着落"
	}
	if !quiet {
		return true, false, "安静"
	}
	if len(s.LastGate.Open) > 0 {
		return true, true, "结束"
	}
	return false, false, ""
}

// badHookReminder 生成一条坏钩子或陌生停下的提醒文本，全程序只此一处。
func badHookReminder(op, lack, errVal, sid string) string {
	msg := op + " 钩子：" + lack
	if errVal != "" {
		msg += "（error: " + errVal + "）"
	}
	if sid != "" {
		msg += "（session: " + sid + "）"
	}
	if op == "stop" {
		msg += "；这一轮要是其实已经停了，在开发那一格里再说一句话"
	}
	return msg
}

func hookProblemFromMind(mind []task.MindItem) string {
	var lines []string
	for _, m := range mind {
		if m.Text == "" {
			continue
		}
		if !slices.Contains(lines, m.Text) {
			lines = append(lines, m.Text)
		}
	}
	slices.Sort(lines)
	return strings.Join(lines, "\n")
}

func syncHookProblem(s *task.State) {
	s.HookProblem = hookProblemFromMind(s.Mind)
}

func hookAskText(s *task.State) string {
	var lines []string
	if s.HookProblem != "" {
		lines = append(lines, s.HookProblem)
	}
	for _, a := range lastAsks(&s.LastGate) {
		lines = append(lines, "看不出这一轮结束没有："+a)
	}
	lines = append(lines, "请看一眼开发那一格：在忙就等它停，空着就按继续")
	return strings.Join(slices.Compact(lines), "\n")
}

// holdAt 统一维护停下的理由和停下来的时刻；按键早于 HeldAt[why] 的不放开。
func holdAt(s *task.State, why string, on bool, at task.Moment) {
	if on {
		if !slices.Contains(s.Held, why) {
			if !at.Zero() {
				recordBoot(&s.Boots, at.Boot)
				if s.HeldAt == nil {
					s.HeldAt = map[string]task.Moment{}
				}
				s.HeldAt[why] = at
			}
		}
		s.Hold(why, true)
		return
	}
	s.Hold(why, false)
	if !slices.Contains(s.Held, why) {
		delete(s.HeldAt, why)
	}
}

func canLiftHold(s *task.State, why string, at task.Moment) bool {
	if !slices.Contains(s.Held, why) {
		return true
	}
	held, ok := s.HeldAt[why]
	if !ok || held.Zero() {
		return true
	}
	if at.Zero() {
		return false
	}
	return compareMoment(at, held, s.Boots) >= 0
}

// Unread 每一眼现算：交付页摆着、未隔离、且那份文件在盘上还没办过。
func unreadFiles(wait *gate.Wait, isolated, hasQuestion, hasDispute bool) []string {
	if wait == nil || wait.Kind != "deliver" || isolated {
		return nil
	}
	var out []string
	if hasQuestion {
		out = append(out, "question.json")
	}
	if hasDispute {
		out = append(out, "dispute.json")
	}
	return out
}

// chatLine 是从对话记录读出来的一行，用来在纯判断里重放三处读记录的时机。
type chatLine struct {
	Sample *task.Sample  `json:",omitempty"`
	Kind   string        `json:",omitempty"` // start, end
	Turn   string        `json:",omitempty"`
	How    string        `json:",omitempty"` // done, interrupted
	Knock  int           `json:",omitempty"`
	Pos    *task.LinePos `json:",omitempty"`
	after  *task.Cursor  // 仅本次读取用来和该行同一条落盘，不进钩子事件
}

// sessionStepData 是落进流水里的一次纯判断输入；重放时直接再走一遍 sessionStep。
type sessionStepData struct {
	Event sessionEvent
	Obs   sessionObs
}

// sessionStep（表 3.1）是纯判断：不碰盘、不取时钟、不发信号。
type sessionEvent struct {
	Kind string `json:",omitempty"` // hook, line, rewrite, adopt, pause, resume, hold, quota, page, tick, look, leaving, exited, grace.done, reborn, reboot

	// hook
	ID          string          `json:",omitempty"`
	Op          string          `json:",omitempty"` // start, stop, session
	SID         string          `json:",omitempty"`
	Turn        string          `json:",omitempty"`
	Path        string          `json:",omitempty"`
	Source      string          `json:",omitempty"`
	Lack        string          `json:",omitempty"`
	Reminder    string          `json:",omitempty"`
	ErrVal      string          `json:",omitempty"`
	ChatSize    *int64          `json:",omitempty"`
	Knock       int             `json:",omitempty"`
	HookAlive   bool            `json:",omitempty"`
	StopBarrier bool            `json:",omitempty"`
	Provisional bool            `json:",omitempty"`
	Quota       bool            `json:",omitempty"`
	Dim         bool            `json:",omitempty"` // 往回翻满上限仍看不清
	KnownLast   bool            `json:",omitempty"` // 压缩前末尾那一轮是否已写结束
	TailKind    string          `json:",omitempty"`
	TailTurn    string          `json:",omitempty"`
	TailPos     *task.LinePos   `json:",omitempty"`
	Born        task.Moment     `json:",omitempty"`
	SeatGen     task.Generation `json:",omitempty"`
	Launch      int             `json:",omitempty"`

	// 一条钩子中间三处读记录（对照 model.py 的 take）：
	// 1) 一进来：PreOwn（own 往回翻，不进最后一道关）→ PreLines（records(upto())，进最后一道关）
	// 2) 同会话换记录：PathOwn（不进关）→ PathLines（records(length)，进关）
	// 3) 换会话：SwitchOwn（不进关）→ SwitchLines（records(length)，进关）
	PreOwn       []chatLine   `json:",omitempty"`
	PreLines     []chatLine   `json:",omitempty"`
	PreCursor    *task.Cursor `json:",omitempty"`
	PathOwn      []chatLine   `json:",omitempty"`
	PathLines    []chatLine   `json:",omitempty"`
	PathCursor   *task.Cursor `json:",omitempty"`
	SwitchOwn    []chatLine   `json:",omitempty"`
	SwitchLines  []chatLine   `json:",omitempty"`
	SwitchCursor *task.Cursor `json:",omitempty"`

	// line
	LineKind string        `json:",omitempty"` // start, end
	LineHow  string        `json:",omitempty"` // done, interrupted
	LinePos  *task.LinePos `json:",omitempty"`

	// resume / hold / quota / page
	Seen     []string   `json:",omitempty"`
	Accepted bool       `json:",omitempty"`
	QuotaOn  bool       `json:",omitempty"`
	Adds     bool       `json:",omitempty"` // ack 一条一条攒
	IsMerge  bool       `json:",omitempty"`
	PageWait *gate.Wait `json:",omitempty"`

	// rewrite / adopt / tick
	RewritePath string           `json:",omitempty"`
	UnheardIDs  []string         `json:",omitempty"`
	Since       map[string]int64 `json:",omitempty"`
	HasQuestion bool             `json:",omitempty"`
	HasDispute  bool             `json:",omitempty"`
}

type sessionObs struct {
	Gen            task.Generation `json:",omitempty"`
	Launch         int             `json:",omitempty"`
	Awake          int64           `json:"-"`          // 醒着的钟不进流水，重放时归零，重起从头等
	Quiet          *bool           `json:",omitempty"` // 安静等满了没有（靠醒着的钟得出的结论）
	Expired        []string        `json:",omitempty"` // tick 时等满一秒要放掉的轮键
	EndAt          int64           `json:",omitempty"` // 看见结束的时刻（醒着的毫秒）
	QuietMS        int64           `json:",omitempty"`
	GraceMS        int64           `json:",omitempty"`
	Now            task.Moment     `json:",omitempty"`
	Blind          bool            `json:",omitempty"`
	PendingRequest bool            `json:",omitempty"` // 结轮时有没有未办的题或申诉（通知规格 excused）
	HasDisk        bool            `json:",omitempty"`
	Disk           task.Snapshot   `json:",omitempty"`
	ChatExists     bool            `json:",omitempty"`
	ChatSize       int64           `json:",omitempty"`
	Verifying      bool            `json:",omitempty"`
	ChatDigest     string          `json:",omitempty"`
	ChatChanged    bool            `json:",omitempty"`
	NextSID        string          `json:",omitempty"`
	LowCutShort    bool            `json:",omitempty"` // 晚到的切回重看时翻够上限且整段都是 more
	RewatchLines   []chatLine      `json:",omitempty"` // switch 重看 [low:seen)，只走 applyLine 不进关
}

type sessionAction struct {
	Kind    string // K, F, A, T, J, V, C, D, L, bad, ask, clear, adopt, pause, resume, quota, unread, knock, finish
	ID      string
	Turn    string
	Knock   int
	How     string
	Quota   task.Moment
	Excused bool
}

type sessionInput struct {
	State *task.State
	Event sessionEvent
	Obs   sessionObs
}

type sessionOutput struct {
	State   *task.State
	Session string
	View    *task.Snapshot
	Actions []sessionAction
	Notes   []string
	Lack    string
	Ask     bool
	Unread  []string
	Since   map[string]int64
	Blocked bool
}

func cloneState(s *task.State) *task.State {
	var out task.State
	task.Must(json.Unmarshal(task.JSON(s), &out))
	out.LastGate.Stir = s.LastGate.Stir
	for role, seat := range s.Seats {
		if seat != nil && out.Seats[role] != nil {
			out.Seats[role].Since = seat.Since
		}
	}
	return &out
}

// observeClock 在决定前、落盘前把靠醒着的钟得出的三个结论定下来，写进 obs。
// 重放时 awake 为 0，直接照流水里记下的值办，不重算。
func observeClock(s *task.State, ev sessionEvent, obs *sessionObs, awake int64) {
	if awake <= 0 {
		return
	}
	obs.Awake = awake
	if ev.Kind == "page" && obs.Quiet == nil {
		quiet := lastLacks(&s.LastGate, awake, obs.QuietMS) != "安静"
		obs.Quiet = &quiet
	}
	if ev.Kind == "tick" && obs.Expired == nil && !obs.Blind && !s.Stuck {
		for k := range s.Unheard {
			if awake-ev.Since[k] >= 1000 {
				obs.Expired = append(obs.Expired, k)
			}
		}
		slices.Sort(obs.Expired)
	}
	if obs.EndAt == 0 {
		obs.EndAt = awake
	}
}

func sessionStep(in sessionInput) sessionOutput {
	s := cloneState(in.State)
	ev, obs := in.Event, in.Obs
	observeClock(in.State, ev, &obs, obs.Awake)
	out := sessionOutput{State: s, Since: maps.Clone(ev.Since)}
	if out.Since == nil {
		out.Since = map[string]int64{}
	}
	act := func(a sessionAction) { out.Actions = append(out.Actions, a) }
	note := func(msg string) { out.Notes = append(out.Notes, msg) }
	here := func() string {
		if p := s.Paths[s.Thread]; p != "" {
			return p
		}
		return s.Transcript
	}
	curKey := func() string { return turnKey(s.TurnGen, s.Turn, s.Thread) }
	ours := func(gen task.Generation, launch int) bool {
		return gen == obs.Gen && launch == obs.Launch
	}
	dropHookHold := func() {
		if !s.Stuck {
			s.Hold("hook", false)
		} else {
			s.Held = slices.DeleteFunc(s.Held, func(x string) bool { return x == "hook" })
		}
	}
	waitTurn := func(k string, ids map[string]task.Moment) {
		if s.Unheard == nil {
			s.Unheard = map[string]map[string]task.Moment{}
		}
		cur, ok := s.Unheard[k]
		subset := ok
		for id := range ids {
			if _, has := cur[id]; !has {
				subset = false
				break
			}
		}
		if !ok || !subset {
			out.Since[k] = obs.Awake
		}
		if cur == nil {
			cur = map[string]task.Moment{}
			s.Unheard[k] = cur
		}
		maps.Copy(cur, ids)
	}
	clearDoubt := func(ids []string, all bool) {
		if all {
			s.Doubt = nil
		} else {
			s.Doubt = slices.DeleteFunc(s.Doubt, func(id string) bool { return slices.Contains(ids, id) })
		}
		s.Mind = slices.DeleteFunc(s.Mind, func(m task.MindItem) bool {
			return m.Kind == "start" && !slices.Contains(s.Doubt, m.ID)
		})
		syncHookProblem(s)
	}
	bad := func(op, id, text string) {
		if s.Handled == nil {
			s.Handled = map[string]bool{}
		}
		s.Handled[id] = true
		note(op)
		if text == "" {
			reason := cmp.Or(ev.Lack, "往回翻够上限仍看不清这一轮在不在")
			text = badHookReminder(op, reason, ev.ErrVal, ev.SID)
		}
		s.Mind = append(s.Mind, task.MindItem{Kind: op, ID: id, Text: text})
		syncHookProblem(s)
		if op == "start" {
			s.Doubt = append(s.Doubt, id)
		}
		act(sessionAction{Kind: "bad", ID: id, How: op})
	}
	ask := func() {
		s.Asked = true
		s.HookAsked = sessionAsks(s)
		holdAt(s, "hook", true, obs.Now)
		act(sessionAction{Kind: "ask"})
	}
	markStuck := func() {
		recordBoot(&s.Boots, obs.Now.Boot)
		if !s.Stuck {
			s.Stuck, s.OddAt = true, obs.Now
		}
		holdAt(s, "read", true, obs.Now)
		act(sessionAction{Kind: "pause"})
	}
	spent := func(on bool, at task.Moment) {
		recordBoot(&s.Boots, at.Boot)
		if compareMoment(at, s.QuotaAt, s.Boots) < 0 {
			note("older")
			return
		}
		s.QuotaAt = at
		act(sessionAction{Kind: "quota", Quota: at, How: map[bool]string{true: "out", false: "back"}[on]})
	}
	closeTurn := func(quota task.Moment, away bool) {
		if s.Turn == "" {
			return
		}
		k := curKey()
		act(sessionAction{Kind: "V", Turn: k})
		if obs.HasDisk {
			d := obs.Disk
			s.View = &d
		}
		s.Just = true
		act(sessionAction{Kind: "K", Turn: k, Quota: quota, Excused: !quota.Zero() || obs.PendingRequest})
		if !quota.Zero() {
			spent(true, quota)
		}
		if !(away && s.TurnSrc == "T" && s.End == 0) {
			if s.Closed == nil {
				s.Closed = map[string]bool{}
			}
			s.Closed[k] = true
		}
		s.Turn, s.TurnGen, s.TurnSrc, s.TurnBorn, s.TurnAt, s.End = "", "", "", nil, nil, 0
		s.TurnHeard, s.TurnMore = nil, nil
		s.Mind = slices.DeleteFunc(s.Mind, func(m task.MindItem) bool { return m.Kind != "start" })
		syncHookProblem(s)
	}
	leaveBehind := func() {
		k := curKey()
		unendedT := s.Turn != "" && s.TurnSrc == "T" && s.End == 0
		closeTurn(task.Moment{}, true)
		if unendedT {
			waitTurn(k, nil)
		}
	}
	finishTurn := func(how string) {
		if s.Turn == "" {
			return
		}
		if s.End == 0 {
			s.End = obs.EndAt
		}
		act(sessionAction{Kind: "V", Turn: curKey()})
		act(sessionAction{Kind: "finish", Turn: curKey(), How: how})
		if how == "interrupted" {
			s.Esc = true
			if obs.GraceMS > 0 && obs.EndAt > 0 {
				s.GraceUntil = obs.EndAt + obs.GraceMS
			}
		}
	}
	openTurn := func(no, src string, knock int, born task.Moment, id string) {
		had := s.Turn != ""
		closeTurn(task.Moment{}, false)
		s.First = false
		if src == "H" && !had && obs.HasDisk {
			d := obs.Disk
			s.View = &d
		}
		k := turnKey(obs.Gen, no, s.Thread)
		heard := map[string]bool{}
		if id != "" {
			heard[id] = true
		}
		if told, ok := s.Unheard[k]; ok {
			delete(s.Unheard, k)
			delete(out.Since, k)
			for tid, tb := range told {
				heard[tid] = true
				born = laterMoment(born, tb, s.Boots)
			}
		}
		if h, ok := s.Halts[k]; ok {
			born = laterMoment(born, h, s.Boots)
		}
		s.Turn, s.TurnGen, s.TurnSrc = no, obs.Gen, src
		if !born.Zero() {
			b := born
			s.TurnBorn = &b
		}
		s.TurnAt, s.TurnHeard, s.TurnMore = nil, heard, map[string]task.Moment{}
		if knock > 0 {
			act(sessionAction{Kind: "knock", Turn: k, Knock: knock})
		}
		if src == "T" && s.Just {
			act(sessionAction{Kind: "V", Turn: k})
		}
		act(sessionAction{Kind: "F"})
		if src == "H" {
			act(sessionAction{Kind: "V", Turn: k})
		}
		act(sessionAction{Kind: src, Turn: k})
		if _, halted := s.Halts[k]; halted {
			finishTurn("done")
		}
	}
	said := func(id string, born task.Moment, size int64, path string) {
		if s.TurnHeard[id] {
			return
		}
		if len(s.TurnHeard) > 0 || s.TurnAt.Before(path, size) {
			if s.TurnMore == nil {
				s.TurnMore = map[string]task.Moment{}
			}
			s.TurnMore[id] = born
		}
		if s.TurnHeard == nil {
			s.TurnHeard = map[string]bool{}
		}
		s.TurnHeard[id] = true
	}
	applyLine := func(l chatLine) {
		k := turnKey(obs.Gen, l.Turn, s.Thread)
		if s.Closed[k] {
			return
		}
		switch l.Kind {
		case "start":
			if s.Turn != "" && curKey() != k && s.TurnBorn != nil {
				// 上一轮的开始拖到这时才写：知道它几时开、且比正干着的早，就是过去的事。
				var was task.Moment
				for _, tb := range s.Unheard[k] {
					was = laterMoment(was, tb, s.Boots)
				}
				if was.Zero() {
					was = s.Halts[k]
				}
				if !was.Zero() && compareMoment(was, *s.TurnBorn, s.Boots) < 0 {
					if s.Closed == nil {
						s.Closed = map[string]bool{}
					}
					s.Closed[k] = true
					delete(s.Unheard, k)
					delete(out.Since, k)
					return
				}
			}
			if s.Turn == "" || curKey() != k {
				openTurn(l.Turn, "T", l.Knock, task.Moment{}, "")
				s.TurnAt = l.Pos
			} else if l.Knock > 0 {
				act(sessionAction{Kind: "knock", Turn: k, Knock: l.Knock})
			}
		case "end":
			if s.Turn != "" && curKey() == k && s.End == 0 {
				finishTurn(l.How)
			}
		}
	}
	// ownLines 只走 applyLine，不进最后一道关的账；recordLines 走 records，先喂最后一道关再走 applyLine。
	ownLines := func(lines []chatLine) {
		if !s.First || obs.ChatChanged {
			return
		}
		for _, l := range lines {
			applyLine(l)
		}
	}
	recordLines := func(lines []chatLine) {
		if s.Isolated {
			return
		}
		if obs.ChatChanged {
			markStuck()
			return
		}
		for _, l := range lines {
			if l.Kind == "meter" {
				continue
			}
			k := turnKey(obs.Gen, l.Turn, s.Thread)
			hint, seen := s.LastGate.Pending[k]
			confirmed := seen && l.Kind == "end" && l.Pos != nil && hint.Path == l.Pos.Path && hint.Size <= l.Pos.Offset
			if confirmed {
				// Keep the original hook time. A later interruption or question must
				// not be settled by the delayed end line of an earlier turn.
				lastHook(&s.LastGate, s.Boots, "stop", k, s.Thread, l.Turn, hint.ID, hint.Born, hint.Path, hint.Size, "", false, obs.Awake, true, 0)
				delete(s.LastGate.Pending, k)
			}
			lastLine(&s.LastGate, s.Boots, l.Kind, k, s.Thread, l.Turn, l.How, l.Pos, obs.Now, obs.Awake, l.Knock)
			applyLine(l)
			if confirmed && ev.Kind == "line" && l.How == "done" && s.Turn != "" && curKey() == k && s.LastGate.Open[k] == nil {
				more := maps.Clone(s.TurnMore)
				closeTurn(task.Moment{}, false)
				if len(more) > 0 {
					waitTurn(k, more)
				}
			}
		}
	}
	squeezed := func(id string, born task.Moment) {
		if compareMoment(born, s.OddAt, s.Boots) < 0 || compareMoment(born, s.Base, s.Boots) < 0 {
			return
		}
		if ev.Dim {
			bad("start", id, ev.Reminder)
			return
		}
		if ev.TailKind == "start" {
			applyLine(chatLine{Kind: "start", Turn: ev.TailTurn, Pos: ev.TailPos})
		}
	}
	switchSession := func(sid, path string, size int64, born task.Moment, src, id string) {
		leaveBehind()
		prevLast := s.Last
		s.Prior = &prevLast
		s.Thread, s.Base, s.Last = sid, born, born
		if s.Paths == nil {
			s.Paths = map[string]string{}
		}
		if path == "" {
			path = cmp.Or(s.Paths[sid], sid)
		}
		seen := s.Chats[path].Offset
		s.Paths[sid], s.PathAt, s.Transcript = path, born, path
		c := s.Chats[path]
		c.Path = path
		c.Offset = chatStartOffset(chatSwitch, seen, size)
		if c.Offset != seen {
			c.Digest = ""
		}
		if ev.SwitchCursor != nil && ev.SwitchCursor.Path == path && ev.SwitchCursor.Offset == c.Offset {
			c = *ev.SwitchCursor
		}
		s.Chats[path] = c
		s.First = true
		act(sessionAction{Kind: "C", ID: sid})
		if src == "startup" || src == "clear" || obs.ChatChanged {
			return
		}
		if src == "compact" {
			squeezed(id, born)
			return
		}
		if obs.LowCutShort {
			bad("start", id, ev.Reminder)
		}
		ownLines(obs.RewatchLines)
	}
	// An incomplete tail is reported in event order. Map order cannot decide
	// which warning is shown first during replay.
	unclearStarts := func() {
		ids := map[string]bool{}
		for k, waiting := range s.Unheard {
			for id := range waiting {
				if slices.Contains(ev.UnheardIDs, id) {
					ids[id] = true
					delete(waiting, id)
				}
			}
			if len(waiting) == 0 {
				delete(s.Unheard, k)
				delete(out.Since, k)
			}
		}
		for _, id := range ev.UnheardIDs {
			if ids[id] {
				bad("start", id, "")
				delete(ids, id)
			}
		}
	}
	adopt := func(dim bool) {
		s.Stuck = false
		holdAt(s, "read", false, task.Moment{})
		delete(s.Odd, here())
		if p := here(); p != "" && obs.ChatExists {
			c := s.Chats[p]
			c.Path, c.Offset, c.Digest = p, obs.ChatSize, obs.ChatDigest
			s.Chats[p] = c
		}
		if s.Turn != "" {
			if s.End != 0 {
				return
			}
			s.Mind = append(s.Mind, task.MindItem{Kind: "lost", Text: "记录换过内容，这一轮停没停已经看不出来，要是它早停了，去那一格再说一句话就接上了"})
			syncHookProblem(s)
			return
		}
		s.First = true
		if dim && len(ev.UnheardIDs) > 0 {
			unclearStarts()
			return
		}
		if len(s.Unheard) > 0 {
			s.TailPending = true
			act(sessionAction{Kind: "adopt"})
		}
	}
	exited := func() {
		if obs.Blind {
			return
		}
		closeTurn(task.Moment{}, false)
		// 隔离结束后换新启动号，等新客户端自己报新会话号；同一启动号重开则接回原会话、原记录，从末尾接着读。
		newLaunch := s.Isolated && !s.Gate.Paused
		p := here()
		if newLaunch {
			s.Isolated = false
			s.Thread, s.Transcript = obs.NextSID, obs.NextSID
			p = obs.NextSID
			if obs.NextSID != "" {
				if s.Paths == nil {
					s.Paths = map[string]string{}
				}
				s.Paths[obs.NextSID] = obs.NextSID
			}
		}
		if p != "" {
			if s.Paths == nil {
				s.Paths = map[string]string{}
			}
			s.Paths[s.Thread] = p
			s.Transcript = p
			c := s.Chats[p]
			c.Path = p
			if newLaunch && obs.NextSID != "" {
				c = task.Cursor{Path: p}
			} else if obs.ChatExists && c.Offset != obs.ChatSize {
				c = task.Cursor{Path: p, Gen: c.Gen, Offset: obs.ChatSize}
			}
			s.Chats[p] = c
		}
		recordBoot(&s.Boots, obs.Now.Boot)
		s.Base, s.Last, s.PathAt, s.Prior = obs.Now, obs.Now, obs.Now, nil
		s.First = true
		s.Mind = nil
		s.Unheard = nil
		s.TailPending = false
		clear(out.Since)
		s.LastGate = lastReset(obs.Awake)
		clearDoubt(nil, true)
		s.Asked, s.HookAsked = false, nil
		dropHookHold()
		syncHookProblem(s)
		act(sessionAction{Kind: "D"})
	}

	switch ev.Kind {
	case "look":
		s.Just = false

	case "hook":
		if !ours(ev.SeatGen, ev.Launch) || s.Handled[ev.ID] {
			break
		}
		recordBoot(&s.Boots, ev.Born.Boot)
		size := int64(0)
		if ev.ChatSize != nil {
			size = *ev.ChatSize
		}
		lack := ev.Lack
		if lack == "" && (ev.Born.Boot == "" || ev.Born.Born == 0) {
			lack = "born"
		}
		if lack == "" && ev.ChatSize == nil {
			lack = "size"
		}
		// 第 1 处读记录：一进来先 own（不进关），再 records(upto())（进关）。
		edge := s.Base
		if s.First && s.Prior != nil {
			edge = *s.Prior
		}
		if ev.Op == "start" && lack == "" && ev.SID == s.Thread && ev.Path == here() &&
			(compareMoment(ev.Born, s.Base, s.Boots) >= 0 || compareMoment(ev.Born, edge, s.Boots) > 0) {
			ownLines(ev.PreOwn)
		}
		recordLines(ev.PreLines)
		if !s.Isolated && !obs.ChatChanged && ev.PreCursor != nil {
			s.Chats[ev.PreCursor.Path] = *ev.PreCursor
		}

		k := turnKey(obs.Gen, ev.Turn, ev.SID)
		_, knownSID := s.Paths[ev.SID]
		known := knownSID || ev.KnownLast
		if ev.Provisional && ev.Op == "stop" && lack == "" {
			if _, done := s.LastGate.Done[k]; !done && !(s.Turn != "" && curKey() == k && s.End != 0) {
				if s.LastGate.Pending == nil {
					s.LastGate.Pending = map[string]task.StopHint{}
				}
				h := s.LastGate.Pending[k]
				if h.ID == "" || compareMoment(ev.Born, h.Born, s.Boots) > 0 {
					s.LastGate.Pending[k] = task.StopHint{ID: ev.ID, Path: ev.Path, Size: size, Born: ev.Born}
				}
				s.LastGate.Stir = obs.Awake
				break
			}
		}
		lastHook(&s.LastGate, s.Boots, ev.Op, k, ev.SID, ev.Turn, ev.ID, ev.Born, ev.Path, size, ev.Source, lack != "", obs.Awake, known, ev.Knock)
		if lack != "" {
			ev.Lack = lack
			bad(ev.Op, ev.ID, ev.Reminder)
			break
		}
		switched := false
		if ev.SID == s.Thread && ev.Path != "" && compareMoment(ev.Born, s.PathAt, s.Boots) > 0 && ev.Op == "session" && ev.Source == "resume" &&
			(ev.Path != here() || !(s.Turn != "" && s.TurnBorn != nil)) {
			switchSession(ev.SID, ev.Path, size, ev.Born, ev.Source, ev.ID)
			switched = true
		} else if ev.SID == s.Thread && ev.Path == here() {
			s.PathAt = laterMoment(s.PathAt, ev.Born, s.Boots)
		} else if ev.SID == s.Thread && ev.Path != "" && compareMoment(ev.Born, s.PathAt, s.Boots) > 0 {
			// 第 2 处读记录：同会话换了一份记录，换过去以后 own → records(length)，再往下看停下/开始。
			if s.Paths == nil {
				s.Paths = map[string]string{}
			}
			_, existed := s.Chats[ev.Path]
			s.Paths[ev.SID], s.PathAt, s.Transcript = ev.Path, ev.Born, ev.Path
			if !existed {
				kind := chatSameNew
				if s.First {
					kind = chatSwitch
				}
				c := s.Chats[ev.Path]
				c.Path = ev.Path
				c.Offset = chatStartOffset(kind, 0, size)
				s.Chats[ev.Path] = c
				if s.First && ev.Op == "start" {
					ownLines(ev.PathOwn)
				}
			}
			recordLines(ev.PathLines)
			if !s.Isolated && !obs.ChatChanged && ev.PathCursor != nil {
				s.Chats[ev.PathCursor.Path] = *ev.PathCursor
			}
		}
		if ev.SID == s.Thread {
			s.Last = laterMoment(s.Last, ev.Born, s.Boots)
		}
		if ev.Op == "stop" {
			if s.Closed[k] {
				break
			}
			delete(s.Unheard, k)
			delete(out.Since, k)
			if s.Turn != "" && curKey() == k {
				var q task.Moment
				if ev.Quota {
					q = ev.Born
				}
				more := maps.Clone(s.TurnMore)
				closeTurn(q, false)
				// Recheck the previous turn's snapshot now. Once we acknowledge
				// this stop the next prompt may already have started editing.
				if ev.StopBarrier && obs.HasDisk {
					act(sessionAction{Kind: "F"})
				}
				if len(more) > 0 {
					waitTurn(k, more)
				}
				break
			}
			if ev.SID != s.Thread && knownSID && compareMoment(ev.Born, s.Base, s.Boots) < 0 {
				break
			}
			if s.Handled == nil {
				s.Handled = map[string]bool{}
			}
			s.Handled[ev.ID] = true
			note("stop")
			if ev.Reminder != "" {
				s.Mind = append(s.Mind, task.MindItem{Kind: "stop", ID: ev.ID, Text: ev.Reminder})
				syncHookProblem(s)
			}
			if s.Halts == nil {
				s.Halts = map[string]task.Moment{}
			}
			s.Halts[k] = laterMoment(s.Halts[k], ev.Born, s.Boots)
			if ev.Quota {
				spent(true, ev.Born)
			}
			break
		}
		if ev.SID != s.Thread {
			cmpLast := compareMoment(ev.Born, s.Last, s.Boots)
			if cmpLast < 0 || (cmpLast == 0 && !ev.HookAlive) {
				note("older")
				break
			}
			// 第 3 处读记录：换了会话，switch 以后 own → records(length)，再往下。
			startLen := size
			if ev.Source == "startup" || ev.Source == "clear" {
				startLen = 0
			}
			switchSession(ev.SID, ev.Path, startLen, ev.Born, ev.Source, ev.ID)
			switched = true
			if ev.Op == "start" {
				ownLines(ev.SwitchOwn)
			}
			recordLines(ev.SwitchLines)
			if !s.Isolated && !obs.ChatChanged && ev.SwitchCursor != nil {
				s.Chats[ev.SwitchCursor.Path] = *ev.SwitchCursor
			}
			edge = s.Base
		}
		if !switched && ev.Op == "session" && ev.Source == "compact" && s.Turn == "" && !obs.ChatChanged {
			squeezed(ev.ID, ev.Born)
		}
		if ev.Op == "session" {
			break
		}
		if compareMoment(ev.Born, s.Base, s.Boots) < 0 && compareMoment(ev.Born, edge, s.Boots) <= 0 && !(s.Turn != "" && curKey() == k) {
			note("older")
			break
		}
		if s.Turn != "" && curKey() != k && s.TurnBorn != nil && compareMoment(ev.Born, *s.TurnBorn, s.Boots) < 0 {
			note("older")
			break
		}
		if s.Turn != "" && curKey() != k && s.TurnSrc == "T" && s.TurnBorn == nil && s.TurnAt != nil && s.TurnAt.Path == ev.Path && size <= s.TurnAt.Offset {
			note("older")
			break
		}
		if s.Closed[k] {
			waitTurn(k, map[string]task.Moment{ev.ID: ev.Born})
			break
		}
		if s.Turn != "" && curKey() == k {
			said(ev.ID, ev.Born, size, ev.Path)
		}
		if !ev.HookAlive {
			if obs.Verifying {
				s.TailPending = true
			}
			if ev.Dim {
				bad(ev.Op, ev.ID, ev.Reminder)
				break
			}
			if s.Turn != "" && curKey() == k {
				b := laterMoment(ev.Born, zeroIfNil(s.TurnBorn), s.Boots)
				s.TurnBorn = &b
			} else {
				waitTurn(k, map[string]task.Moment{ev.ID: ev.Born})
			}
			break
		}
		if s.Turn == "" || curKey() != k {
			openTurn(ev.Turn, "H", ev.Knock, ev.Born, ev.ID)
			break
		}
		s.TurnSrc = "H"
		b := laterMoment(ev.Born, zeroIfNil(s.TurnBorn), s.Boots)
		s.TurnBorn = &b
		act(sessionAction{Kind: "F"})
		if ev.Knock > 0 {
			act(sessionAction{Kind: "knock", Turn: k, Knock: ev.Knock})
		}
		act(sessionAction{Kind: "V", Turn: k})
		act(sessionAction{Kind: "J", Turn: k})

	case "line":
		recordLines([]chatLine{{Kind: ev.LineKind, Turn: ev.Turn, How: ev.LineHow, Knock: ev.Knock, Pos: ev.LinePos}})

	case "chat.tail":
		s.TailPending = false
		if ev.Dim {
			unclearStarts()
		} else {
			ownLines(ev.PreOwn)
		}
		for k := range s.Unheard {
			out.Since[k] = obs.Awake
		}
	case "rewrite":
		if s.Odd == nil {
			s.Odd = map[string]bool{}
		}
		s.Odd[ev.RewritePath] = true
		if ev.RewritePath == here() {
			if s.Stuck {
				recordBoot(&s.Boots, obs.Now.Boot)
				s.OddAt = obs.Now
				if s.HeldAt == nil {
					s.HeldAt = map[string]task.Moment{}
				}
				s.HeldAt["read"] = obs.Now
			} else {
				markStuck()
			}
			if s.Turn != "" {
				s.TurnAt = nil
			}
		}

	case "adopt":
		adopt(ev.Dim)

	case "pause":
		recordBoot(&s.Boots, ev.Born.Boot)
		if compareMoment(ev.Born, s.KeyAt, s.Boots) < 0 {
			if slices.Contains(s.Held, "user") {
				break // 已经因为暂停停着，先按的暂停后到也算收下。
			}
			note("older")
			break
		}
		s.KeyAt = ev.Born
		holdAt(s, "user", true, ev.Born)
		act(sessionAction{Kind: "pause"})

	case "resume":
		recordBoot(&s.Boots, ev.Born.Boot)
		clearDoubt(ev.Seen, false)
		lastLooked(&s.LastGate, s.Boots, ev.Seen)
		s.Asked, s.HookAsked = false, nil
		dropHookHold()
		if s.Stuck && (ev.Born.Zero() || compareMoment(ev.Born, s.OddAt, s.Boots) > 0) {
			adopt(ev.Dim)
		}
		for _, why := range []string{"read", "jobs", "seat", "startup"} {
			if why == "read" && s.Stuck {
				continue
			}
			if canLiftHold(s, why, ev.Born) {
				holdAt(s, why, false, ev.Born)
			}
		}
		keepUser := slices.Contains(s.Held, "user") && !ev.Born.Zero() && compareMoment(s.KeyAt, ev.Born, s.Boots) > 0
		s.KeyAt = laterMoment(s.KeyAt, ev.Born, s.Boots)
		if !keepUser && !s.Stuck {
			holdAt(s, "user", false, ev.Born)
			if len(s.Held) == 0 {
				act(sessionAction{Kind: "resume"})
			}
		}

	case "reopen":
		if ev.ID != "" && canLiftHold(s, ev.ID, ev.Born) {
			holdAt(s, ev.ID, false, ev.Born)
			act(sessionAction{Kind: "resume", ID: ev.ID})
		}

	case "ask":
		ask()

	case "hold":
		if ev.Accepted {
			recordBoot(&s.Boots, ev.Born.Boot)
			if compareMoment(ev.Born, s.KeyAt, s.Boots) < 0 {
				note("older")
			} else {
				s.KeyAt = ev.Born
				holdAt(s, "user", true, ev.Born)
				act(sessionAction{Kind: "pause"})
			}
		}

	case "quota":
		spent(ev.QuotaOn, ev.Born)

	case "page.at":
		recordBoot(&s.Boots, ev.Born.Boot)
		if compareMoment(ev.Born, s.PageAt, s.Boots) > 0 {
			s.PageAt = ev.Born
		}

	case "page":
		if !ev.Adds {
			recordBoot(&s.Boots, ev.Born.Boot)
			if compareMoment(ev.Born, s.PageAt, s.Boots) < 0 {
				note("older")
				break
			}
			s.PageAt = ev.Born
		}
		out.Unread = unreadFiles(ev.PageWait, s.Isolated, ev.HasQuestion, ev.HasDispute)
		if ev.PageWait != nil && (s.Gate.Wait == nil || s.Gate.Wait.ID != ev.PageWait.ID || s.Gate.Wait.Kind != ev.PageWait.Kind) {
			out.Blocked = true
			break
		}
		if sessionProjection(s) != "idle" {
			out.Blocked = true
			break
		}
		quiet := obs.Quiet != nil && *obs.Quiet
		blocked, needAsk, lack := heldBack(s, quiet)
		out.Blocked, out.Ask, out.Lack = blocked, needAsk, lack
		if needAsk {
			ask()
			break
		}
		if ev.IsMerge {
			for _, f := range out.Unread {
				act(sessionAction{Kind: "unread", ID: f})
			}
		}

	case "tick":
		if obs.Blind || s.Stuck {
			for k := range s.Unheard {
				out.Since[k] = obs.Awake
			}
			break
		}
		for _, k := range obs.Expired {
			ids, ok := s.Unheard[k]
			if !ok {
				continue
			}
			delete(s.Unheard, k)
			delete(out.Since, k)
			for id := range ids {
				if s.Handled == nil {
					s.Handled = map[string]bool{}
				}
				s.Handled[id] = true
			}
		}

	case "leaving":
		closeTurn(task.Moment{}, false)
		s.Isolated, s.Esc = true, false
		act(sessionAction{Kind: "L"})

	case "exited":
		exited()

	case "grace.done":
		s.Esc, s.GraceUntil = false, 0
		if s.Turn != "" && s.End != 0 {
			closeTurn(task.Moment{}, false)
		}
	}

	if s.Asked && len(s.Doubt) == 0 && len(s.LastGate.Open) == 0 {
		// 关引起的停，结束的凭据后来到了自己解开；坏开始引起的不解。
		s.Asked, s.HookAsked = false, nil
		dropHookHold()
		if !s.Stuck && !slices.Contains(s.Held, "user") {
			act(sessionAction{Kind: "clear"})
		}
	}
	if s.Asked {
		s.HookAsked = sessionAsks(s)
	}
	out.Session = sessionProjection(s)
	out.View = s.View
	if out.Unread == nil {
		out.Unread = unreadFiles(s.Gate.Wait, s.Isolated, ev.HasQuestion, ev.HasDispute)
	}
	return out
}

func zeroIfNil(m *task.Moment) task.Moment {
	if m == nil {
		return task.Moment{}
	}
	return *m
}
