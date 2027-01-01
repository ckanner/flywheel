package main

import (
	"cmp"
	"context"
	"fmt"

	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

func (j *runner) observe(t task.Snapshot) facts {
	d := facts{Code: t.Code, Table: t.Table}
	// 离线补记对话时仍可结旧轮，信箱停着不能采入信和回执。
	if j.Mailbox != "" {
		return d
	}
	if l := j.Gate.Letter; l != nil && l.State != "done" && l.State != "void" {
		j.withMail(func() {
			if task.Receipt(l.ID) {
				d.Receipt = l.ID
			}
		})
	}
	j.readRequests(&d)
	return d
}

func turnKey(gen task.Generation, turn string, session ...string) string {
	return task.SourceKey(gen, cmp.Or(session...), turn)
}

func (j *runner) currentTurn() string {
	return turnKey(j.TurnGen, j.Turn, j.Thread)
}

func (j *runner) confirmStart() {
	key := j.currentTurn()
	if j.Turns[key] || j.HookProblem != "" {
		return
	}
	j.Turns[key] = true
	if knock := j.matchKnockByPrompt(j.prompt); knock > 0 {
		j.Gate.TurnStarted(key, j.Gate.Letter.ID, knock)
	}
}

func (j *runner) sameTurn(gen task.Generation, turn string) bool {
	return gen.Matches(j.TurnGen) && turn != "" && turn == j.Turn
}

// timeout 只通过 sessionStep 结轮（exited），用于客户端确认已退出或换代收尾。
// 即使没有开着的一轮，也会借 exited 解开上一代留下的坏开始和最后一道关停；
// 已经全部清干净时直接返回，避免每眼重写时间戳导致停不下来。
func (j *runner) timeout() {
	s := j.State
	if s.Turn == "" && !s.Asked && len(s.Doubt) == 0 && len(s.Mind) == 0 && len(s.Unheard) == 0 &&
		len(s.LastGate.Open) == 0 && len(s.LastGate.Done) == 0 && len(s.LastGate.Over) == 0 &&
		s.LastGate.End.Zero() && s.LastGate.Moved.Zero() && !(s.Isolated && !s.Gate.Paused) {
		return
	}
	v := j.currentView()
	d := j.observe(v)
	born, boot := task.Stamp()
	exists, size := false, int64(0)
	if p := j.herePath(); p != "" {
		if info, err := task.Stat(p); err == nil {
			exists, size = true, info.Size()
		}
	}
	hasPend := j.hasPendingRequest()
	d.Session = &sessionStepData{
		Event: sessionEvent{Kind: "exited"},
		Obs: sessionObs{
			Gen: j.Seats["dev"].Gen, Launch: j.Gate.Launch,
			QuietMS: task.QuietWait().Milliseconds(), GraceMS: task.GraceWait().Milliseconds(),
			Now: task.Moment{Boot: boot, Born: born}, HasDisk: v.Code != "", Disk: v,
			PendingRequest: hasPend, ChatExists: exists, ChatSize: size,
		},
	}
	j.record("timeout", d)
}

// closeTurnOnStop 仅给 stopped（任务彻底停止）调用，同样经由 sessionStep 结轮。
func (j *runner) closeTurnOnStop(quota bool, at int64, d facts, w gate.Seen) {
	if j.Turn == "" {
		return
	}
	v := j.currentView()
	born, boot := task.Stamp()
	j.runSessionStep(&sessionStepData{
		Event: sessionEvent{Kind: "exited"},
		Obs: sessionObs{
			Gen: j.Seats["dev"].Gen, Launch: j.Gate.Launch,
			Now: task.Moment{Boot: boot, Born: born}, HasDisk: v.Code != "", Disk: v,
		},
	}, d, w)
	if quota {
		j.Gate.QuotaOut()
	}
}

type badLine struct {
	Found    string          `json:",omitempty"`
	ResetGen task.Generation `json:",omitempty"`
	Offset   int64           `json:",omitempty"`
	Path     string
	Number   int
	Text     string
}

func (b *badLine) Error() string {
	if b.ResetGen != "" {
		return fmt.Sprintf("%s 读过的内容变了或不见了，原来读到 %d 字节，继续将从现在的末尾读", b.Path, b.Offset)
	}
	return fmt.Sprintf("%s 第 %d 行损坏，继续将跳过该行", b.Path, b.Number)
}

// 先读登记再读文件，读完复核。中间换了座位，就按新登记中的分界重读。
func (j *runner) transcript(t task.Snapshot) {
	j.readTranscript(t, j.herePath())
}

func (j *runner) readTranscript(t task.Snapshot, path string) {
	j.readTranscriptTo(t, path, -1)
}

func (j *runner) readTranscriptTo(t task.Snapshot, path string, toOffset int64) {
	defer j.chatBatch()()
	if path == "" || j.Isolated {
		return
	}
	c := proc.ClientAt("dev", j.Gate.Launch)
	if c.SeatGen == "" {
		return
	}
	pos := j.Chats[path]
	pos.Path = path
	lines, next, changed, exists, _, more := j.scanChat(path, pos, toOffset, !c.Alive())
	if c.Record != proc.ClientAt("dev", j.Gate.Launch).Record {
		task.Check(fmt.Errorf("%s：座位已换代，等待核对对话记录", path))
	}
	if changed {
		task.Check(&badLine{Path: path, ResetGen: c.SeatGen, Offset: pos.Offset, Found: j.scan.found})
	}
	if !exists {
		if j.TailPending {
			j.record("session.step", facts{Session: &sessionStepData{Event: sessionEvent{Kind: "chat.tail"}, Obs: sessionObs{Gen: c.SeatGen}}})
		}
		return
	}
	if len(lines) > 0 || next != pos {
		j.applyChatLines(t, path, lines, next, c.SeatGen)
	}
	// 没读到头不算出错，但这一眼不下放行结论，也不提前按客户端已退结轮。
	if more {
		task.Check(context.Canceled)
	}
	if j.TailPending {
		tail := j.recoverUnheard(path, next.Offset)
		if tail == nil {
			tail = &sessionStepData{Event: sessionEvent{Kind: "chat.tail"}, Obs: sessionObs{Gen: c.SeatGen}}
		}
		j.record("session.step", facts{Session: tail})
	}
	if len(lines) > 0 && !proc.ClientAt("dev", j.Gate.Launch).Alive() {
		j.timeout()
	}
}

func (j *runner) applyChatLines(t task.Snapshot, path string, lines []chatLine, next task.Cursor, gen task.Generation) {
	if len(lines) == 0 {
		next.Gen = gen
		if next != j.Chats[path] {
			j.record("transcript.read", facts{Cursor: &next})
		}
		return
	}
	// 查不出文件身份时照“读不明”放弃这一眼，不先推进游标。
	hasPend := j.hasPendingRequest()
	born, boot := task.Stamp()
	var lastCur task.Cursor
	for _, cl := range lines {
		kind := "transcript.start"
		if cl.Kind == "end" {
			kind = "end"
			if cl.How == "interrupted" {
				kind = "interrupted"
			}
		}
		snap := t
		// 记录里先看见下一轮并会顶掉正开着的一轮：结上一轮看的是此刻盘上的代码。
		if cl.Kind == "start" && j.Turn != "" && turnKey(gen, cl.Turn, j.Thread) != j.currentTurn() {
			snap = j.tree()
		}
		cur := next
		if cl.after != nil {
			cur = *cl.after
		}
		cur.Gen = gen
		d := facts{Code: snap.Code, Table: snap.Table, Cursor: &cur}
		if (cl.Kind == "start" || (task.Config.Writer().Native && cl.Kind == "end" && cl.How == "done")) && j.Mailbox == "" {
			d = j.observe(snap)
			d.Cursor = &cur
		}
		d.Sample = cl.Sample
		if cl.Kind == "meter" {
			j.record("provider.meter", d)
			lastCur = cur
			continue
		}
		d.Session = &sessionStepData{
			Event: sessionEvent{
				Kind: "line", LineKind: cl.Kind, Turn: cl.Turn, LineHow: cl.How,
				Knock: cl.Knock, LinePos: cl.Pos,
			},
			Obs: sessionObs{
				Gen: gen, Launch: j.Gate.Launch,
				QuietMS: task.QuietWait().Milliseconds(), GraceMS: task.GraceWait().Milliseconds(),
				Now: task.Moment{Boot: boot, Born: born}, HasDisk: snap.Code != "", Disk: snap,
				PendingRequest: hasPend,
			},
		}
		j.record(kind, d)
		lastCur = cur
	}
	next.Gen = gen
	if next != lastCur {
		j.record("transcript.read", facts{Cursor: &next})
	}
}
