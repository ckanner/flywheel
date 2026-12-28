package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 对拍的下半截：照着规格排好的操作，在真的收件夹、对话记录、.fw 里各写各的，再让裁判自己看。

type outerWorld struct {
	j           *runner
	code, table int
	session     string            // 现在是哪个会话
	next        string            // 这一步走完是哪个会话：换启动号的，新座位开出来才算
	proofs      map[string]string // 每份证据核对出来是什么
	slow        map[string]bool   // 要等“核对完”那一步才有结论
	ready       map[string]*result
	late        *outerOld // 决定换会话以后，旧客户端才写下的
	lateAt      int       // 旧客户端是哪个启动号的
	race        int       // 正要再看一眼的时候落盘的回执和代码
	asked       int
	skew, awake int64
	texts       []string        // 用过的每一句话
	rids        map[int]string  // 规格那边的返工号，对应这边的
	started     map[string]bool // 对话记录里写过开始的
	born        int64           // 迟到的钩子是早先出生的
	start       int64           // 这一串从哪一刻开始
	src         string
	gated       int    // 最后一道关单独停下来问了几回
	before      *int64 // 这一轮的开始还没写进记录的时候，它有多长
}

var outer *outerWorld

func outerJudge(t *testing.T) *runner {
	task.Must(os.Unsetenv("FW_OUTER_AWAKE")) // 上一串走到几点，和这一串无关
	task.Must(os.Unsetenv("FW_OUTER_SKEW"))
	home, tree := t.TempDir(), t.TempDir()
	task.Must(os.Setenv("FW_HOME", home))
	task.Must(os.Setenv("FW_HOST", "none"))
	task.Init("judge", "T1")
	task.Config.Tree, task.Config.Segments = tree, 1
	task.Config.MS.Grace, task.Config.MS.Lost = 3_600_000, 3_600_000_000
	task.Must(exec.Command("git", "init", "-q", tree).Run())
	attach()
	j := &runner{State: task.New()}
	j.h = host.FromEnv()
	j.h.Register()
	j.bindMailbox()
	j.record("restart", facts{})
	return j
}

func outerTree() task.Snapshot {
	return task.Snapshot{Code: fmt.Sprint("c", outer.code), Table: fmt.Sprint("t", outer.table)}
}

func outerStart(j *runner) {
	j.job = &proc.JobRun{Kind: j.Stage, Key: strings.Join(j.jobKey(), "/"), Out: task.Dir + "rounds/none/out"}
}

func outerDone(j *runner) *facts {
	if j.job == nil || j.Turn != "" {
		return nil
	}
	kind := j.job.Kind
	if kind == "verify" && !outer.slow[j.Dispute.Evidence] {
		return &facts{Result: &result{Proof: outer.proofs[j.Dispute.Evidence]}}
	}
	r := outer.ready[kind]
	if r == nil {
		return nil
	}
	delete(outer.ready, kind)
	return &facts{Result: r}
}

func outerClients(j *runner) {
	n := j.Gate.Launch
	if r := j.seat("dev", n); r.Alive() {
		j.checkHealth("dev", proc.ClientAt("dev", n))
		j.knock(r)
		return
	}
	if outer.late != nil && n != outer.lateAt { // 等安静的时候同一个启动号还可能重开一格，那不算换
		outer.leave(outer.late)
		outer.late = nil
	}
	was, again := j.Seats["dev"].Gen, proc.ClientAt("dev", n).SeatGen != ""
	j.replaceSeat("dev", n, false, soon())
	gen := j.Seats["dev"].Gen
	if gen == "" || again && gen == was { // 停着的时候不重开：那一格里没有客户端，不能替它登记
		return
	}
	r := proc.Self()
	r.SeatGen = gen
	task.Save(hook.Path("dev", n), proc.Client{Record: r, Launch: n, Healthy: true})
	src := "resume"
	if outer.session != outer.next && !again { // 同一个启动号再开一格，接回的是原来的会话
		src = "startup"
	}
	if !again {
		outer.session = outer.next
	}
	outer.source(src)
}

func outerMid(j *runner) {
	if outer.race != 0 {
		outer.receipt()
		outer.code, outer.race = outer.race, 0
	}
}

func (o *outerWorld) box() string  { return mailDir() }
func (o *outerWorld) chat() string { return task.Dir + "chat-" + o.session }

func (o *outerWorld) receipt() {
	id := o.j.Gate.Letter.ID
	task.Save(o.box()+"done/"+task.Num(id)+".json", map[string]any{"letter": id, "how": "changed"})
}

func (o *outerWorld) leave(f *outerOld) {
	path := o.box() + f.Name + ".json"
	r := task.Request{ID: f.ID, Contract: f.Contract, Question: f.Text}
	if f.Name == "dispute" {
		r = task.Request{ID: f.ID, Contract: f.Contract, Issue: f.Issue, Evidence: f.Text}
	}
	switch f.How {
	case "half":
		task.Put(path, []byte(`{"ID":"`+f.ID+`","Contr`), 0o600)
	case "nocontract":
		r.Contract = 0
		fallthrough
	default:
		task.Save(path, r)
	}
}

// post 是钩子投进收件夹的一条。开始的钩子还等着裁判，别的投下就走了。
func (o *outerWorld) post(m task.Message, gone ...bool) {
	me := proc.Self()
	m.Launch, m.SeatGen, m.PID, m.Path = o.j.Gate.Launch, o.j.Seats["dev"].Gen, me.PID, o.chat()
	o.asked++
	m.HookPID, m.HookBorn = me.PID, cmp.Or(o.born, me.Born+int64(o.asked)) // 平常一条比一条晚出生
	born := stampNow()
	if o.born != 0 {
		born = o.start
	}
	if m.Op != "start" || len(gone) > 0 {
		m.HookPID = 99999999
	}
	if m.Session == "" && !strings.Contains(m.InputError, "session_id") {
		m.Session = o.session
	}
	if strings.Contains(m.InputError, "transcript_path") {
		m.Path = ""
	}
	// 开场的种类、那时记录有多长，是钩子当场看到的
	all := bornAt(m, born)
	if all["ChatSize"] = 0; m.Op == "session" {
		all["source"] = o.src
	}
	if i, err := os.Stat(o.chat()); err == nil {
		all["ChatSize"] = i.Size()
	}
	if o.before != nil && m.Op == "start" { // 送到得比记录晚，起来得比记录早
		all["ChatSize"] = *o.before
	}
	saveIn(fmt.Sprintf("%sin/h%06d.json", task.Dir, o.asked), all)
}

// source 递一条会话消息，说明是哪种开场。
func (o *outerWorld) source(src string) {
	o.src = src
	o.post(task.Message{Op: "session"})
}

// again 在记录里给已经开始了的一轮再写一次开始：同一轮里又送进来一句。
func (o *outerWorld) again(turn int, prompt string) {
	delete(o.started, fmt.Sprint(o.j.Seats["dev"].Gen, "/", o.session, "/", turn))
	o.line("start", turn, map[string]string{"prompt": prompt})
}

func (o *outerWorld) line(kind string, turn int, rest map[string]string) {
	key := fmt.Sprint(o.j.Seats["dev"].Gen, "/", o.session, "/", turn)
	if kind == "start" {
		if o.started[key] {
			return
		}
		o.started[key] = true
	} else if !o.started[key] { // 开始的钩子先到，记录里的开始这时才补上
		o.line("start", turn, map[string]string{"prompt": ""})
	}
	rest["type"], rest["turn"] = kind, fmt.Sprint(turn)
	f, err := os.OpenFile(o.chat(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	task.Must(err)
	_, err = f.WriteString(strings.ReplaceAll(string(task.JSON(rest)), "\n", "") + "\n")
	task.Must(err)
	task.Must(f.Close())
}

// receive 先把记录读到头再收：收件夹空着的那一眼，裁判也照样读。有东西要收的时候，读到哪儿由收的那一段自己定。
func (o *outerWorld) receive() {
	o.j.soon()
	files := task.Files("in")
	if len(files) == 0 && !o.j.blind && !o.j.Isolated {
		o.j.look("对话记录", func() { o.j.transcript(o.j.view) })
	}
	o.j.input(files)
}

// look 裁判一直看到没有动静为止。
func (o *outerWorld) look() bool {
	for range 60 {
		seq, job := o.j.Seq, o.j.job
		o.receive()
		if o.j.blocking.PID != 0 { // 钩子答完就退了
			o.j.blocking.PID = 99999999
		}
		o.j.tick()
		if o.j.Seq == seq && o.j.job == job && len(task.Files("in")) == 0 {
			return true
		}
	}
	return false
}

// awakePass 醒着过了一阵。合着盖子的那一阵只叫 pass。
func (o *outerWorld) awakePass(ms int64) {
	o.pass(ms) // 醒着的时候，别的钟也在走
	o.awake += ms
	task.Must(os.Setenv("FW_OUTER_AWAKE", strconv.FormatInt(o.awake, 10)))
}

func (o *outerWorld) pass(ms int64) {
	o.skew += ms
	task.Must(os.Setenv("FW_OUTER_SKEW", strconv.FormatInt(o.skew, 10)))
}

// ask 是你按的一下。只看一眼就该有答复。
func (o *outerWorld) ask(op string, a ...string) bool {
	o.asked++
	name := fmt.Sprintf("a%06d.json", o.asked)
	saveIn(task.Dir+"in/"+name, task.Message{Op: op, Args: a})
	o.receive()
	var why string
	return task.Read(task.Dir+"out/"+name, &why) && why == ""
}

// The high-level generator has no last-turn gate. If the operator's
// action was explicitly refused there, require a fresh press on the same
// page after confirming. Never replay a pending or already accepted press.
func (o *outerWorld) askPage(refused bool, op string, a ...string) bool {
	received := o.ask(op, a...)
	j := o.j
	if received || refused || !j.Asked || len(j.Doubt) != 0 || len(j.LastGate.Open) == 0 {
		return received
	}
	var why string
	if !task.Read(fmt.Sprintf("%sout/a%06d.json", task.Dir, o.asked), &why) || why == "" {
		return false
	}
	o.gated++
	if !o.ask("resume", g5Asked(j)...) || !o.look() || j.Gate.Paused || j.Gate.Wait == nil || task.Num(j.Gate.Wait.ID) != a[0] {
		return false
	}
	return o.ask(op, a...)
}

func (o *outerWorld) begin(p *outerOp) {
	turn := map[string]string{"prompt": "随便聊聊"}
	if p.Knock > 0 {
		l := *o.j.Gate.Letter
		l.Knock = l.Knocks[p.Knock-1]
		turn["prompt"] = hook.Note(&l)
	}
	m := task.Message{Op: "start", Turn: fmt.Sprint(p.Turn), Prompt: turn["prompt"]}
	m = outerLack(m, p.Lack)
	chat := func() { o.line("start", p.Turn, turn) }
	if p.First {
		chat()
		o.source(p.Src)
	}
	seen := !p.New || p.First && p.Src == "clear" // 裁判先从记录里看到了它
	if strings.HasPrefix(p.Start, "chat") && seen && !p.First {
		size := int64(0)
		if i, err := os.Stat(o.chat()); err == nil {
			size = i.Size()
		}
		o.before = &size
		defer func() { o.before = nil }()
	}
	switch p.Start {
	case "hook", "bad":
		o.post(m)
	case "chat":
		chat()
	case "chathook", "chatbad": // 记录先到：裁判已经从记录里看到了，钩子才来
		chat()
		if seen {
			o.look()
		}
		o.post(m)
	case "hookchat", "badchat":
		o.post(m)
		o.receive()
		chat()
	case "chatgone": // 字段齐全，可是等满走了，裁判回来才看到
		chat()
		if seen {
			o.look()
		}
		o.post(m, true)
	case "gonechat":
		o.post(m, true)
		o.receive()
		chat()
	}
	if p.Start == "bad" { // 整轮很短，对话记录还没写，停下就到了
		o.receive()
		o.finish(p, "hook")
		o.look()
		chat()
		if o.look(); !p.NoEnd {
			o.finish(p, "chat")
		} else {
			o.awakePass(task.GraceWait().Milliseconds() + 1)
		}
	}
}

// outerLack 钩子缺一个字段。
func outerLack(m task.Message, lack string) task.Message {
	switch lack {
	case "turn":
		m.Turn, m.InputError = "", "缺少 turn_id 或 prompt_id"
	case "prompt":
		m.Prompt, m.InputError = "", "缺少 prompt"
	case "session":
		m.InputError = "缺少 session_id"
	case "path":
		m.InputError = "缺少 transcript_path"
	}
	return m
}

// dwell 隔着一秒看好几眼：要是在数三眼，早该数满了。
func (o *outerWorld) dwell() {
	for range readLimit + 1 {
		o.awakePass(1100)
		o.look()
	}
}

// spoil 盘上搁过一份写了一半的，看了好几眼，又没了。原来在那儿的（早办过的）放回去还是那一份。
func (o *outerWorld) spoil(name string) {
	path, aside := o.box()+name+".json", task.Dir+"aside"
	had := os.Rename(path, aside) == nil
	task.Put(path, []byte(`{"id":"半份`), 0o600)
	o.dwell()
	task.Must(os.Remove(path))
	if had {
		task.Must(os.Rename(aside, path))
	}
}

func (o *outerWorld) finish(p *outerOp, how string) {
	m := task.Message{Op: "stop", Turn: fmt.Sprint(p.Turn)}
	if p.Quota {
		m.Error = "quota"
	}
	end := map[string]string{"how": "done"}
	if p.Op == "esc" {
		end["how"] = "interrupted"
	}
	unclear := m
	unclear.Turn = ""
	switch how {
	case "hook":
		o.post(m)
	case "none":
		o.line("end", p.Turn, end)
	case "chathook":
		o.line("end", p.Turn, end)
		o.look()
		o.post(m)
	case "chat":
		o.line("end", p.Turn, end)
	case "chatbad":
		o.line("end", p.Turn, end)
		o.look()
		o.post(unclear)
	case "badchat":
		o.post(unclear)
		o.receive()
		o.line("end", p.Turn, end)
	}
	if strings.HasSuffix(how, "chat") || how == "chatbad" { // 停下的钩子没来，等够了自己结掉
		o.look()
		o.awakePass(task.GraceWait().Milliseconds() + 1)
	}
}

// outerUnread 从练习工作树独立列出未办的文件，不走裁判的发布路径。
func outerUnread(j *runner) []string {
	if j.Gate.Wait == nil || j.Gate.Wait.Kind != "deliver" || j.Isolated || j.Mailbox != "" {
		return nil
	}
	var live []string
	for _, name := range []string{"question.json", "dispute.json"} {
		info, err := os.Stat(task.Mail(name))
		if os.IsNotExist(err) {
			continue
		}
		task.Must(err)
		if !j.UsedFiles[task.FileIDOf(info).String()] {
			live = append(live, name)
		}
	}
	return live
}

// outerBrief 一步写成一行，没用上的不写。
func outerBrief(p outerOp) string {
	var all map[string]any
	task.Must(json.Unmarshal(task.JSON(p), &all))
	text := p.Op
	for _, k := range slices.Sorted(maps.Keys(all)) {
		if v := fmt.Sprint(all[k]); k != "Op" && k != "Want" && !slices.Contains([]string{"", "0", "false", "<nil>", "[]"}, v) {
			text += " " + k + "=" + string(task.JSON(all[k]))
		}
	}
	return text
}

// outerRun 走一串。返回一样的有几步，和头一处不一样。
func outerRun(t *testing.T, ops []outerOp) (done int, why string) {
	defer func() { // 外层不肯读、不肯办，也是和规格不一样
		if e := recover(); e != nil {
			why = fmt.Sprintf("外层停下来了：%v\n%s", e, task.JSON(ops[done]))
		}
	}()
	j := outerJudge(t)
	o := &outerWorld{j: j, session: ops[0].Session, proofs: map[string]string{}, slow: map[string]bool{}, ready: map[string]*result{},
		rids: map[int]string{}, started: map[string]bool{}, start: stampNow()}
	outer = o
	o.pass(0)
	var trail []string
	for n, p := range ops {
		done = n
		wait, ok := "0", true
		if w := o.j.Gate.Wait; w != nil {
			wait = task.Num(w.ID)
		}
		if (p.Op == "talk" || p.Op == "turn" || p.Op == "join") && !proc.ClientAt("dev", o.j.Gate.Launch).Alive() {
			return n, fmt.Sprintf("客户端尚未重开，不能从已退出的进程发送 %s", p.Op)
		}
		if p.Spoil != "" {
			o.spoil(p.Spoil)
		}
		if old := p.Old; old != nil {
			o.texts = append(o.texts, old.Text)
			if !old.Late {
				o.leave(old)
				if old.Dwell {
					o.dwell()
				}
			} else if p.Op != "stuck" {
				o.late, o.lateAt = old, o.j.Gate.Launch
			}
		}
		if o.next = p.Session; p.To != "" {
			o.session = p.To
		}
		if p.Extra > 0 { // 这个会话在别的终端里用过
			o.line("start", p.Extra, map[string]string{"prompt": "别处聊的"})
			if p.Ended {
				o.line("end", p.Extra, map[string]string{"how": "done"})
			}
		}
		o.race = p.Race
		if p.Q != nil {
			task.Save(o.box()+"question.json", p.Q)
		}
		if p.D != nil {
			o.proofs[p.D.Evidence], o.slow[p.D.Evidence] = p.Proof, p.Slow
			task.Save(o.box()+"dispute.json", p.D)
		}
		if p.Receipt {
			o.receipt()
		}
		if p.Code+p.Table != 0 {
			o.code, o.table = p.Code, p.Table
		}
		for _, i := range p.Open {
			o.texts = append(o.texts, i[1])
		}
		if p.Text != "" {
			o.texts = append(o.texts, p.Text)
		}
		switch p.Op {
		case "begin", "files", "rewrite", "edit":
		case "remove":
			task.Must(os.Remove(o.box() + p.Gone + ".json"))
		case "reseat": // 客户端没了。新的一格由裁判自己开，接回同一个会话
			c := proc.ClientAt("dev", o.j.Gate.Launch)
			c.PID, c.Born = 99999999, 1
			task.Save(hook.Path("dev", o.j.Gate.Launch), c)
		case "join": // 忙着的时候送进来的，并进这一轮：同一个轮号又响一次开始
			l := *o.j.Gate.Letter
			l.Knock = l.Knocks[p.Knock-1]
			if p.Start != "hook" {
				o.again(p.Turn, hook.Note(&l))
			}
			if p.Start != "chat" {
				o.post(outerLack(task.Message{Op: "start", Turn: fmt.Sprint(p.Turn), Prompt: hook.Note(&l)}, p.Lack))
			}
		case "strange": // 从没见过的会话来的停下
			m := task.Message{Op: "stop", Turn: "1", Session: fmt.Sprint("别处", n)}
			if p.Quota {
				m.Error = "quota"
			}
			o.post(m)
		case "ghost": // 换了会话，会话、开始两条都坏了：它在干活，裁判以为空着
			if p.To != "" {
				o.src = "clear"
				o.post(outerLack(task.Message{Op: "session"}, "path"))
			}
			prompt := "随便聊聊"
			if p.Knock > 0 {
				l := *o.j.Gate.Letter
				l.Knock = l.Knocks[p.Knock-1]
				prompt = hook.Note(&l)
			}
			o.post(outerLack(task.Message{Op: "start", Turn: fmt.Sprint(p.Turn), Prompt: prompt}, p.Lack))
			o.receive()
			o.line("start", p.Turn, map[string]string{"prompt": prompt})
		case "ghoststop":
			o.line("end", p.Turn, map[string]string{"how": "done"})
			m := outerLack(task.Message{Op: "stop", Turn: fmt.Sprint(p.Turn)}, p.Lack)
			if p.Quota {
				m.Error = "quota"
			}
			o.post(m)
		case "broken":
			task.Put(o.box()+p.Name+".json", []byte(`{"id":"半份`), 0o600)
			o.dwell() // 看够几眼还读不懂才停
		case "turn", "talk":
			o.begin(&p)
		case "stop", "esc":
			o.finish(&p, p.Stop)
		case "wait":
			o.awakePass(task.GraceWait().Milliseconds() + 1)
		case "lost":
			o.awakePass(task.LostWait().Milliseconds())
		case "switch":
			o.source(p.Src)
		case "work": // 干到一半：写下的上面已经落盘了，裁判看一眼，再来一条缺字段的
			if o.look(); p.Noise != "" {
				o.post(outerLack(task.Message{Op: p.Noise, Turn: fmt.Sprint(p.Turn), Prompt: "又说一句"}, p.Lack))
			}
		case "late": // 早就结了的那一轮，钩子又来一条
			m := outerLack(task.Message{Op: "start", Turn: fmt.Sprint(p.Turn), Prompt: "早先说的", Session: p.Of}, p.Lack)
			if p.Lack == "session" {
				m.Session = ""
			}
			o.born = 1
			switch p.Late {
			case "stop", "badstop":
				m.Op = "stop"
				o.post(m)
			case "gone":
				o.post(m, true)
			case "badstart", "alive": // alive：还等着，可是明确比上次换会话早
				o.post(m)
			}
			o.born = 0
		case "prove":
			ok = o.j.Stage == "verify"
			o.slow[o.j.Dispute.Evidence] = false
		case "check":
			ok = o.j.Stage == "check"
			fails, open := []issue{}, []issue{}
			for _, i := range p.Fails {
				fails = append(fails, issue{i[0], i[1]})
			}
			for _, i := range p.Open {
				open = append(open, issue{i[0], i[1]})
			}
			o.ready["check"] = &result{Fails: fails}
			if len(fails) == 0 {
				o.ready["review"] = &result{Open: open}
			}
		case "reply":
			ok = o.j.Stage == "appeal"
			o.ready["appeal"] = &result{Kept: &p.Kept}
		case "answer":
			ok = o.ask("answer", wait, p.Text)
		case "hold":
			ok = o.ask("pause") // 题里没写“先停下”那一项，效果一样：暂停，题留着
		case "decide", "stuck":
			ok = o.ask("decide", wait, p.Side, p.Text)
			if p.Op == "stuck" {
				if p.Old != nil && p.Old.Late {
					o.leave(p.Old)
				}
			}
		case "rework":
			was := map[string]bool{}
			for rid := range o.j.Gate.Rework {
				was[rid] = true
			}
			ok = o.askPage(p.No, "rework", wait, p.Text) != p.No
			for rid := range o.j.Gate.Rework {
				if !was[rid] {
					o.rids[p.Rid] = rid
				}
			}
		case "ack":
			ok = o.askPage(p.No, "ack", wait, o.rids[p.Rid]) != p.No
		case "merge":
			ok = o.askPage(p.No, "merge", wait) != p.No
		case "contract":
			a := []string{task.Num(o.j.Gate.Contract + 1), p.Text}
			if len(p.Drop) > 0 {
				a = append(a, "--drop", strings.Join(p.Drop, ","))
			}
			ok = o.ask("contract", a...)
		case "pause":
			ok = o.ask("pause")
		case "resume": // 照 fw ctl resume 那样，带上现状里写给你看过的是哪几条坏开始
			ok = o.ask("resume", g5Asked(o.j)...)
			o.dwell() // 还有读不懂的那份：看够几眼才又停下
		case "out", "back":
			ok = o.ask("quota", p.Op)
			o.dwell()
		case "restart":
			// spoil 可以恰好在退出前挪回原件。重启后的页面应反映此刻的文件，
			// 而非上一次发布时尚在盘上的临时文件。其余字段仍与原状态直接比。
			atRestart := *o.j.State
			atRestart.Unread = outerUnread(o.j)
			was, h := string(task.JSON(&atRestart)), o.j.h
			o.j = replay(true)
			o.j.h = h
			// 与裁判启动时一样，在原工作树上重新核对信箱、发布现状。Unread 只在发布时现算。
			o.j.publish()
			if string(task.JSON(o.j.State)) != was {
				return n, fmt.Sprintf("重放出来的不一样\n原来 %s\n重放 %s", was, task.JSON(o.j.State))
			}
			o.j.record("restart", facts{})
		default:
			t.Fatalf("不认得的操作 %q", p.Op)
		}
		settled := o.look()
		o.awakePass(task.QuietWait().Milliseconds()) // 收不回来的事要先安静满：规格里没有这一段，走过去再比
		settled = o.look() && settled
		if j := o.j; j.Asked && !p.Want.Asked && len(j.Doubt) == 0 && len(j.LastGate.Open) > 0 {
			// 规格里没有最后一道关。它单独停下来问的，照话里说的看一眼、按继续，再接着比
			ok = o.ask("resume", g5Asked(j)...) && ok
			settled = o.look() && settled
			o.gated++
		}
		j := o.j
		if live := outerUnread(j); !slices.Equal(live, j.Unread) {
			return n, fmt.Sprintf("交付页未读清单与工作树不一致，想要 %v，实际 %v", live, j.Unread)
		}
		want := string(task.JSON(p.Want))
		trail = append(trail, outerBrief(p))
		got := outerState(j)
		got.Doubt = p.Want.Doubt // 只留疑、还没碰到要问的事，看不出来也不用看
		var letter string
		if got.Letter != "" && got.Letter != "void" && got.Letter != "done" {
			letter = j.Mail[j.Gate.Letter.ID]
			for _, s := range p.Want.Says {
				if strings.Contains(letter, s) {
					got.Says = append(got.Says, s)
				}
			}
		}
		var wrong []string
		for _, s := range o.texts {
			if strings.Contains(letter, s) && !slices.Contains(p.Want.Says, s) {
				wrong = append(wrong, "信里多了 "+s)
			}
		}
		if o.race != 0 {
			wrong = append(wrong, "没有再看一眼")
		}
		if have := string(task.JSON(got)); !ok || !settled || have != want || len(wrong) != 0 {
			return n, fmt.Sprintf("照办了=%v，停得下来=%v，阶段 %q，停着 %v，问题 %q，提醒 %q\n%s\n最近几步：\n  %s\n规格 %s\n外层 %s", ok, settled, j.Stage, j.Held, j.Problem, j.Warning,
				strings.Join(wrong, "\n"), strings.Join(trail[max(0, len(trail)-5):], "\n  "), want, have)
		}
	}
	return len(ops), ""
}
