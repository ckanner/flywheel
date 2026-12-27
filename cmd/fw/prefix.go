package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"os"
	"slices"
	"syscall"

	"github.com/ckanner/flywheel/internal/task"
)

// 流水只保存完整前缀的摘要。内存里的增量状态可能含原文，重启后按预算从头重建。
type chatProof struct {
	found    string
	info     os.FileInfo
	h        hash.Hash
	at       int64
	count    int
	complete bool
	forced   bool
}
type chatScan struct {
	found  string
	proofs map[string]*chatProof
	// 待核消息所报的边界可由钩子流水重建，核完前不改变已证实的游标。
	skip          map[string]int64
	replacing     *chatProof
	active, force bool
	budget        int64
	warning       string
	forced        map[string]bool
}

func (j *runner) chatBatch() func() {
	b := &j.scan
	if b.active {
		return func() {}
	}
	b.active = true
	b.budget = task.ChatLimit
	b.forced = map[string]bool{}
	if b.proofs == nil {
		b.proofs = map[string]*chatProof{}
	}
	return func() { b.active = false; b.force = false }
}
func (j *runner) verifyChat() {
	defer j.chatBatch()()
	j.scan.force = true
	defer func() { j.scan.force = false }()
	j.transcript(j.currentView())
}

func sameChatInfo(a, b os.FileInfo) bool {
	if a == nil || b == nil || !os.SameFile(a, b) || a.Size() != b.Size() || !a.ModTime().Equal(b.ModTime()) {
		return false
	}
	return a.Sys().(*syscall.Stat_t).Ctimespec == b.Sys().(*syscall.Stat_t).Ctimespec
}

func (p *chatProof) sum() string {
	if p.at == 0 {
		return ""
	}
	return hex.EncodeToString(p.h.Sum(nil))
}

func (p *chatProof) add(raw []byte) {
	p.h.Write(raw)
	p.at += int64(len(raw))
}

func (j *runner) checkingChat(p *chatProof, n int64) {
	p.count++
	j.scan.warning = fmt.Sprintf("正在核对对话记录，第 %d 眼，还差 %d MB", p.count, (n+(1<<20)-1)>>20)
	j.requestWait = j.scan.warning
	if j.TailPending {
		for k := range j.Unheard {
			j.unheardSince[k] = task.Awake()
		}
	}
	j.refresh()
}

// 文件身份和时间只用来决定何时重读。认不认仍由 chatIdentity 比内容。
// 对向前跳的位置，也先核已读的那段，再把跳过的字节算进去。
func (j *runner) prefix(f *os.File, info os.FileInfo, cur *task.Cursor) (*chatProof, bool, bool) {
	path := cur.Path
	b := &j.scan
	p := b.proofs[path]
	prior := j.Chats[path]
	force := b.force && !b.forced[path]
	same := p != nil && sameChatInfo(p.info, info)
	appendOnly := p != nil && p.complete && p.at > 64<<10 && os.SameFile(p.info, info) && info.Size() > p.info.Size()
	if p == nil || p.at > cur.Offset || (!same && !appendOnly) || force && p.complete && !p.forced {
		p = &chatProof{h: sha256.New(), info: info}
		b.proofs[path] = p
	}
	if force {
		p.forced = true
	}
	p.info = info
	p.complete = false
	check := task.ScanCheckpoint()
	var buf []byte
	for _, end := range []int64{min(prior.Offset, cur.Offset), cur.Offset} {
		for p.at < end {
			if b.budget <= 0 {
				j.checkingChat(p, cur.Offset-p.at)
				return p, false, false
			}
			check()
			if buf == nil {
				buf = make([]byte, min(end-p.at, 1<<20, b.budget))
			}
			n, err := f.ReadAt(buf[:min(int64(len(buf)), end-p.at, b.budget)], p.at)
			if err == io.EOF {
				delete(b.proofs, path)
				return p, true, true
			}
			task.Check(err)
			p.add(buf[:n])
			b.budget -= int64(n)
		}
		if p.at == prior.Offset && chatIdentity(path, j.Chats, true, info.Size(), 0, p.sum()) == chatChanged {
			delete(b.proofs, path)
			b.warning = ""
			return p, true, true
		}
	}
	if cur.Digest != "" && cur.Digest != p.sum() {
		delete(b.proofs, path)
		b.warning = ""
		return p, true, true
	}
	p.count = 0
	p.complete = true
	if force {
		p.forced = false
		b.forced[path] = true
	}
	cur.Digest = p.sum()
	b.warning = ""
	return p, true, false
}

// 整次回查都要装得下，才从本眼扣除。分批核验占用了额度时，不能把剩下的几字节当作“翻够了”。
func (j *runner) allowBack(obs *sessionObs, n int64) bool {
	n = min(max(n, 0), task.ChatBack())
	if obs.Verifying || j.scan.budget < n {
		obs.Verifying = true
		return false
	}
	j.scan.budget -= n
	return true
}

// 只取尾部连续同一轮的开始，不把交接前的历史重放成新的一轮。
func (j *runner) recoverUnheard(path string, end int64) *sessionStepData {
	if len(j.Unheard) == 0 || j.Turn != "" || end == 0 {
		return nil
	}
	budget := min(end, task.ChatBack())
	if j.scan.budget < budget {
		j.checkingChat(&chatProof{}, budget)
		task.Check(context.Canceled)
	}
	lines, cut, ok := readBackLines(path, 0, end, budget, j.matchKnockByPrompt)
	if !ok {
		return nil
	}
	j.scan.budget -= budget
	ev := sessionEvent{Kind: "chat.tail"}
	gen := j.Seats["dev"].Gen
	for i := len(lines) - 1; i >= 0; i-- {
		line := lines[i]
		if line.Kind == "more" {
			continue
		}
		cut = false
		key := turnKey(gen, line.Turn, j.Thread)
		if line.Kind == "start" && !j.Closed[key] && len(j.Unheard[key]) > 0 {
			ev.PreOwn = []chatLine{line}
		}
		break
	}
	if cut {
		ev.Dim = true
		for _, ids := range j.Unheard {
			for id := range ids {
				ev.UnheardIDs = append(ev.UnheardIDs, id)
			}
		}
		slices.Sort(ev.UnheardIDs)
	}
	return &sessionStepData{Event: ev, Obs: sessionObs{Gen: gen, Launch: j.Gate.Launch, Now: nowMoment()}}
}

// 从同一打开的文件判断旧记录是否回来，并在确实放弃旧内容时把新摘要与末尾同时落入继续事件。
// 大记录的核对可以跨多眼。中途文件有动静就重核，不能把两份文件的摘要拼在一起。
func (j *runner) replacement(path string) (cur task.Cursor, changed, exists, ready bool) {
	defer j.chatBatch()()
	b := &j.scan
	old := j.Chats[path]
	f, err := task.OpenRead(path)
	if os.IsNotExist(err) {
		b.found = "missing"
		b.replacing = nil
		b.warning = ""
		return cur, true, false, true
	}
	task.Check(err)
	defer f.Close()
	noChatReadAhead(f)
	info, err := f.Stat()
	task.Check(err)
	p := b.replacing
	if p == nil || !sameChatInfo(p.info, info) {
		p = &chatProof{info: info, h: sha256.New()}
		b.replacing = p
	}
	check := task.ResumeCheckpoint()
	buf := make([]byte, min(info.Size(), 1<<20))
	for _, end := range []int64{min(old.Offset, info.Size()), info.Size()} {
		for p.at < end {
			if b.budget == 0 {
				j.checkingChat(p, info.Size()-p.at)
				return
			}
			check()
			n, err := f.ReadAt(buf[:min(int64(len(buf)), end-p.at, b.budget)], p.at)
			task.Check(err)
			p.add(buf[:n])
			b.budget -= int64(n)
		}
		if p.at == min(old.Offset, info.Size()) {
			b.found = fmt.Sprint(info.Size())
			if old.Offset <= info.Size() && b.skip[path] <= info.Size() {
				b.found += "/" + p.sum()
			}
			if info.Size() < old.Offset && info.Size() <= 64<<10 {
				b.found += "/" + p.sum()
			}
			p.found = b.found
		}
		if p.at == old.Offset && chatIdentity(path, j.Chats, true, info.Size(), b.skip[path], p.sum()) == chatSame {
			b.replacing = nil
			b.warning = ""
			return old, false, true, true
		}
	}
	latest, err := task.Stat(path)
	task.Check(err)
	if !sameChatInfo(info, latest) {
		b.replacing = nil
		return
	}
	b.found = p.found
	cur = task.Cursor{Path: path, Offset: info.Size(), Digest: p.sum()}
	p.complete = true
	b.proofs[path] = p
	b.replacing = nil
	b.warning = ""
	return cur, true, true, true
}
