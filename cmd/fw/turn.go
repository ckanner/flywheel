package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

func readRequest(name string, used map[string]bool) *task.Request {
	var q task.Request
	path := task.Config.Tree + "/.fw/" + name + ".json"
	if !task.Read(path, &q) || used[q.ID] {
		return nil
	}
	if q.ID == "" {
		task.Check(&os.PathError{Op: "读取", Path: path, Err: fmt.Errorf("缺少编号")})
	}
	return &q
}

func (j *runner) pendingDispute() bool {
	return j.Dispute.ID != "" && !j.UsedDisputes[j.Dispute.ID]
}

func (j *runner) observe(t task.Snapshot) facts {
	d := facts{Code: t.Code, Table: t.Table}
	if l := j.Gate.Letter; l != nil && l.State != "done" && l.State != "void" && task.Receipt(l.ID) {
		d.Receipt = l.ID
	}
	// 文件可能已被下一条申诉替换，先把核对中的这一条办完。
	if j.pendingDispute() {
		current := j.Dispute
		d.Dispute = &current
	} else {
		d.Question = readRequest("question", j.UsedQuestions)
		d.Dispute = readRequest("dispute", j.UsedDisputes)
	}
	return d
}

func turnKey(gen task.Generation, turn string) string {
	return string(gen) + "/" + turn
}

func (j *runner) sameTurn(gen task.Generation, turn string) bool {
	return gen.Matches(j.TurnGen) && turn != "" && turn == j.Turn
}

func (j *runner) timeout() {
	if j.Turn == "" {
		return
	}
	d := j.observe(j.view)
	d.Gen, d.ID = j.TurnGen, j.Turn
	j.record("timeout", d)
}

func (j *runner) stopped(quota bool, at int64, d facts, w gate.Seen) {
	if j.Turn == "" {
		return
	}
	j.confirmStart()
	j.Gate.TurnStopped(turnKey(j.TurnGen, j.Turn), quota || d.Question != nil || d.Dispute != nil, w)
	if quota {
		j.Gate.QuotaOut()
	}
	if hook.Pending(j.State) {
		j.Sent = at
	}
	j.TurnGen, j.Turn, j.End, j.Session = "", "", 0, "idle"
	// 打断后可以继续聊天，后来的对话不能缩短留给用户的时间。
	if at < j.GraceUntil {
		j.Session = "grace"
	} else {
		j.GraceUntil = 0
	}
}

func (j *runner) accept(m task.Message, at int64, d facts, w gate.Seen) {
	if m.Op == "plan" {
		j.PlanThread = m.Session
		return
	}
	if m.Op == "stop" && !j.sameTurn(m.SeatGen, m.Turn) {
		return
	}
	if m.Op == "start" && (m.Turn == "" || j.Turns[turnKey(m.SeatGen, m.Turn)]) {
		return
	}
	if m.Session != "" {
		j.Transcript, j.Thread = m.Path, m.Session
	}
	if j.Opening {
		j.Opening = false
		if !j.Redelivery {
			j.Sent = at
		}
	}
	if m.Op == "stop" {
		j.stopped(m.Error == "quota", at, d, w)
	}
	if m.Op != "start" {
		return
	}
	if !j.sameTurn(m.SeatGen, m.Turn) {
		j.stopped(false, at, d, w)
	}
	j.view = task.Snapshot{Code: d.Code, Table: d.Table}
	j.Redelivery = false
	j.prompt, j.TurnGen, j.Turn, j.Session = m.Prompt, m.SeatGen, m.Turn, "busy"
	if m.PID != 0 {
		w.Session = "grace"
		j.Gate.Step(w)
		j.confirmStart()
	}
}

func (j *runner) confirmStart() {
	key := turnKey(j.TurnGen, j.Turn)
	if j.Turns[key] {
		return
	}
	j.Turns[key] = true
	if l := j.Gate.Letter; l != nil && l.Launch == j.Gate.Launch {
		for _, knock := range l.Knocks {
			if j.prompt == hook.Note(&gate.Letter{ID: l.ID, Knock: knock}) {
				j.Gate.TurnStarted(key, l.ID, knock)
				break
			}
		}
	}
}

type badLine struct {
	ResetGen task.Generation `json:",omitempty"`
	Offset   int64           `json:",omitempty"`
	Path     string
	Number   int
	Text     string
}

func (b *badLine) Error() string {
	if b.ResetGen != "" {
		return fmt.Sprintf("%s 短于已读位置或换代分界 %d，继续将从头读", b.Path, b.Offset)
	}
	return fmt.Sprintf("%s 第 %d 行损坏，继续将跳过该行", b.Path, b.Number)
}

// 先读登记再读文件，读完复核。中间手动换了座位，就按新登记中的分界重读。
func (j *runner) transcript(t task.Snapshot) {
	path := j.Transcript
	if path == "" {
		return
	}
	c := proc.ClientAt("dev", j.Gate.Launch)
	if c.SeatGen == "" {
		return
	}
	pos := j.Chats[path]
	pos.Path = path
	b, err := task.ReadAfter(path, pos.Offset, task.ChatLimit)
	if os.IsNotExist(err) {
		return
	}
	more := err == io.ErrShortBuffer
	if err != nil && !more && err != io.ErrUnexpectedEOF {
		task.Check(err)
	}
	if c.Record != proc.ClientAt("dev", j.Gate.Launch).Record {
		task.Check(fmt.Errorf("%s：座位已换代，等待核对对话记录", path))
	}
	short := func(offset int64) {
		task.Check(&badLine{Path: path, ResetGen: c.SeatGen, Offset: offset})
	}
	if err == io.ErrUnexpectedEOF {
		short(pos.Offset)
	}
	gen := c.SeatGen
	for _, cut := range c.Cuts(pos) {
		if cut.Path != path || cut.Offset <= pos.Offset {
			continue
		}
		n := cut.Offset - pos.Offset
		if !cut.Gen.Valid() {
			task.Check(fmt.Errorf("%s：无法核对旧座位的对话分界 %d", path, cut.Offset))
		}
		if n > int64(len(b)) {
			if !more {
				short(cut.Offset)
			}
			gen = cut.Gen
			break
		}
		j.lines(t, &pos, cut.Gen, b[:n], true)
		b = b[n:]
	}
	if more {
		// 批次末尾不等于换代或文件末尾。半行留给下一眼，追上以前不能放行。
		n := bytes.LastIndexByte(b, '\n') + 1
		if n == 0 && len(b) == task.ChatLimit {
			task.Check(fmt.Errorf("%s 第 %d 行超过 %d 字节", path, pos.Line+1, task.ChatLimit))
		}
		j.lines(t, &pos, gen, b[:n], false)
		task.Check(context.Canceled)
	}
	j.lines(t, &pos, gen, b, !c.Alive())
}

// 位置和这一行的决定一起进流水。中途退出，既不跳过未处理的行，也不重算已处理的行。
func (j *runner) lines(t task.Snapshot, pos *task.Cursor, gen task.Generation, b []byte, closed bool) {
	if j.Turn != "" && !gen.Matches(j.TurnGen) {
		j.timeout()
	}
	before := pos.Offset
	last := time.Now()
	for line := range bytes.Lines(b) {
		if time.Since(last) >= 100*time.Millisecond {
			if task.Orphaned() || task.ControlPending(task.Dir+"in/", task.PausedPoll) {
				task.Check(context.Canceled)
			}
			last = time.Now()
		}
		if pos.NoLF {
			// 上次已经认过完整的 JSON，换行符可能在下一次写入时才到。
			pos.NoLF = false
			if bytes.Equal(line, []byte("\n")) || bytes.Equal(line, []byte("\r\n")) {
				pos.Offset += int64(len(line))
				continue
			}
		}
		var e struct{ Type, Turn, Prompt, How string }
		err := json.Unmarshal(line, &e)
		if err == nil && (e.Type == "" || (e.Type == "start" || e.Type == "end") && e.Turn == "") {
			err = fmt.Errorf("对话记录缺少类型或轮次")
		}
		if err != nil && line[len(line)-1] != '\n' {
			if closed {
				pos.Gen, pos.Partial = gen, true
				pos.Offset += int64(len(line))
			}
			break
		}
		pos.Gen = gen
		pos.NoLF = line[len(line)-1] != '\n'
		pos.Line++
		pos.Offset += int64(len(line))
		if pos.Partial {
			// 换代处旧行的残片不算新消息。新客户端直接写了完整 JSON 则从这里另起一行。
			pos.Partial = false
			if err != nil {
				continue
			}
		}
		if err != nil {
			bad := badLine{Path: pos.Path, Number: pos.Line, Text: string(line)}
			if j.skipped[bad] {
				continue
			}
			task.Check(fmt.Errorf("%w：%v", &bad, err))
		}
		if e.Type == "start" && !j.sameTurn(gen, e.Turn) && !j.Turns[turnKey(gen, e.Turn)] {
			d := j.observe(t)
			d.Cursor = pos
			d.Message = &task.Message{Op: "start", Launch: j.Gate.Launch, SeatGen: gen, Turn: e.Turn, Prompt: e.Prompt}
			j.record("transcript.start", d)
		}
		if e.Type == "end" && j.sameTurn(gen, e.Turn) && j.End == 0 {
			kind := "end"
			if e.How == "interrupted" {
				kind = "interrupted"
			}
			j.record(kind, facts{ID: e.Turn, Gen: gen, Cursor: pos})
		}
	}
	if pos.Offset != before && j.Chats[pos.Path] != *pos {
		j.record("transcript.read", facts{Cursor: pos})
	}
	if closed {
		j.timeout()
	}
}
