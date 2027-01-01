package main

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"slices"

	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/seat"
	"github.com/ckanner/flywheel/internal/task"
	"golang.org/x/sys/unix"
)

// 对话记录的读取、往回翻、压缩尾行与重看。全部只读盘并把行交给 sessionStep。

// APFS can prefetch another full block range after a long sequential
// scan. Ask it to stop at our budget. The logical byte limit applies even
// on filesystems that ignore the hint.
func noChatReadAhead(f *os.File) {
	_, _ = unix.FcntlInt(f.Fd(), unix.F_RDAHEAD, 0)
}

func nativeDoor() string {
	if task.Config.Writer().Native {
		return task.Config.Writer().Door
	}
	return ""
}

// 从 [max(floor, end-limit), end) 读取完整行。
// 只有上限落在一行中间（前一个字节不是换行）时，才丢掉开头那半行。
func readBackLines(path string, floor, endOffset, limit int64, matchKnock func(string) int) (lines []chatLine, cut, ok bool) {
	if path == "" || endOffset <= floor {
		return nil, false, true
	}
	f, err := task.OpenFile(path, os.O_RDONLY, 0)
	if os.IsNotExist(err) {
		return nil, false, false
	}
	task.Check(err)
	defer f.Close()
	noChatReadAhead(f)
	info, err := f.Stat()
	task.Check(err)
	end := min(endOffset, info.Size())
	if end <= floor {
		return nil, false, true
	}
	if limit <= 0 {
		limit = task.ChatBack()
	}
	start := max(floor, end-limit)
	midLine := false
	if start > floor {
		var prev [1]byte
		if _, err := f.ReadAt(prev[:], start-1); err == nil && prev[0] != '\n' {
			midLine = true
		}
	}
	_, err = f.Seek(start, io.SeekStart)
	task.Check(err)
	buf := make([]byte, end-start)
	_, err = io.ReadFull(f, buf)
	task.Check(err)
	cut = start > floor
	if midLine {
		// 上限落在一行中间：那半行不算翻到；正好落在行首的整行保留。
		if nl := bytes.IndexByte(buf, '\n'); nl >= 0 {
			start += int64(nl + 1)
			buf = buf[nl+1:]
		} else {
			return nil, true, true
		}
	}
	off := start
	var nativeTurn string
	check := task.ScanCheckpoint()
	for raw := range bytes.Lines(buf) {
		check()
		if len(raw) == 0 || raw[len(raw)-1] != '\n' {
			off += int64(len(raw))
			continue
		}
		e, err := seat.Decode(nativeDoor(), raw, &nativeTurn)
		if err == nil && (e.Type == "start" || e.Type == "end" || e.Type == "more") {
			cl := chatLine{
				Kind: e.Type,
				Turn: e.Turn,
				How:  e.How,
				Pos:  &task.LinePos{Path: path, Offset: off},
			}
			if e.Type == "start" && matchKnock != nil {
				cl.Knock = matchKnock(e.Prompt)
			}
			lines = append(lines, cl)
		}
		off += int64(len(raw))
	}
	return lines, cut, true
}

// 往回找正干着的那一轮（own）。扫描到 max(curOffset, endOffset) 定起点，但只补认游标以前已读过的行。
func ownLinesBack(path, turn string, curOffset, endOffset int64, matchKnock func(string) int) ([]chatLine, bool) {
	all, cut, ok := readBackLines(path, 0, endOffset, task.ChatBack(), matchKnock)
	if !ok {
		return nil, false
	}
	low := -1
	seenAny := false
	for i := len(all) - 1; i >= 0; i-- {
		k := all[i].Kind
		if k == "more" || (k != "start" && k != "end") {
			continue
		}
		seenAny = true
		if all[i].Turn == turn && k == "start" {
			low = i
		} else {
			break
		}
	}
	if !seenAny && cut {
		return nil, true
	}
	if low < 0 {
		return nil, false
	}
	var out []chatLine
	for i := low; i < len(all); i++ {
		if all[i].Kind == "start" && all[i].Turn == turn && all[i].Pos.Offset < curOffset {
			out = append(out, all[i])
		}
	}
	return out, false
}

// compact 往回看最后一条非 more 行，用来认正干着的一轮或闲着时的压缩。
func compactTail(path string, endOffset int64) (tailKind, tailTurn string, tailPos *task.LinePos, dim, knownLast bool) {
	lines, cut, ok := readBackLines(path, 0, endOffset, task.ChatBack(), nil)
	if !ok {
		return "", "", nil, false, false
	}
	for i := len(lines) - 1; i >= 0; i-- {
		if lines[i].Kind == "more" {
			continue
		}
		return lines[i].Kind, lines[i].Turn, lines[i].Pos, false, lines[i].Kind == "end"
	}
	if cut && endOffset > 0 {
		return "", "", nil, true, false
	}
	return "", "", nil, false, false
}

// 晚到的切回消息：把 [max(msgLen, seen-ChatBack), seen) 再看一遍，没结过的轮照开。
func rewatchChat(path string, msgLen, seen int64, matchKnock func(string) int) ([]chatLine, bool) {
	if seen <= msgLen {
		return nil, false
	}
	lines, cut, ok := readBackLines(path, msgLen, seen, task.ChatBack(), matchKnock)
	if !ok {
		return nil, false
	}
	var out []chatLine
	allMore := true
	for _, cl := range lines {
		if cl.Kind != "more" {
			allMore = false
		}
		if cl.Kind == "start" || cl.Kind == "end" {
			out = append(out, cl)
		}
	}
	if cut && allMore {
		return out, true
	}
	return out, false
}

// 从 curOffset 读到 toOffset（-1 表示读到文件末尾），不推进 state，只返回读到的行与新游标。
func (j *runner) scanChat(path string, cur task.Cursor, toOffset int64, closed bool) (lines []chatLine, next task.Cursor, changed bool, exists bool, size int64, more bool) {
	defer j.chatBatch()()
	next = cur
	next.Path = path
	j.scan.found = "missing"
	if path == "" {
		return nil, next, false, false, 0, false
	}
	if target := j.scan.skip[path]; target > cur.Offset {
		cur = task.Cursor{Path: path, Gen: cur.Gen, Offset: target}
	}
	f, err := task.OpenRead(path)
	if os.IsNotExist(err) {
		kind := chatIdentity(path, j.Chats, false, 0, cur.Offset)
		return nil, next, kind == chatMissing || kind == chatChanged, false, 0, false
	}
	task.Check(err)
	defer f.Close()
	noChatReadAhead(f)
	info, err := f.Stat()
	task.Check(err)
	exists, size = true, info.Size()
	j.scan.found = fmt.Sprint(size)
	if chatIdentity(path, j.Chats, true, size, cur.Offset) == chatChanged || size < cur.Offset {
		// 变短时无需读完整记录就能判断。短记录顺手留下内容标识，防止停着时再换一份同样短的。
		if size < j.Chats[path].Offset && size <= 64<<10 {
			if size > j.scan.budget {
				return nil, next, false, true, size, true
			}
			buf := make([]byte, size)
			_, e := f.ReadAt(buf, 0)
			task.Check(e)
			j.scan.budget -= size
			p := chatProof{h: sha256.New()}
			p.add(buf)
			j.scan.found += "/" + p.sum()
		}
		return nil, next, true, true, size, false
	}
	verified := cur
	p, done, changed := j.prefix(f, info, &verified)
	if !done || changed {
		if changed {
			j.scan.found += "/" + p.sum()
		}
		return nil, next, changed, true, size, !done
	}
	next = verified
	end := size
	if toOffset >= 0 {
		end = min(size, toOffset)
	}
	if end <= cur.Offset {
		return nil, next, false, true, size, false
	}
	limit := min(end-cur.Offset, int64(task.ChatLimit), j.scan.budget)
	if limit == 0 {
		j.checkingChat(p, end-cur.Offset)
		return nil, next, false, true, size, true
	}
	b := make([]byte, limit)
	_, err = f.ReadAt(b, cur.Offset)
	j.scan.budget -= limit
	cut := end-cur.Offset > limit
	more = cut
	if err == io.EOF {
		return nil, next, true, true, size, false
	}
	task.Check(err)
	if cut {
		n := bytes.LastIndexByte(b, '\n') + 1
		if n == 0 && len(b) == task.ChatLimit {
			task.Check(fmt.Errorf("%s 第 %d 行超过 %d 字节", path, next.Line+1, task.ChatLimit))
		}
		b = b[:n]
	}
	check := task.ScanCheckpoint()
	advance := func() { p.add(b[p.at-cur.Offset : next.Offset-cur.Offset]); next.Digest = p.sum() }
	var inert []byte
	for raw := range bytes.Lines(b) {
		check()
		lineStart := next.Offset
		if next.NoLF {
			next.NoLF = false
			if bytes.Equal(raw, []byte("\n")) || bytes.Equal(raw, []byte("\r\n")) {
				next.Offset += int64(len(raw))
				continue
			}
		}
		// Consecutive, byte-identical background lines have no turn or
		// usage effects. Compare against only the immediately preceding
		// validated line in this buffer. Still check cancellation, count
		// every line and hash all bytes, even on a match.
		if bytes.Equal(raw, inert) {
			next.Line++
			next.Offset += int64(len(raw))
			continue
		}
		inert = nil
		e, err := seat.Decode(nativeDoor(), raw, &next.NativeTurn)
		if err != nil && raw[len(raw)-1] != '\n' {
			if closed {
				next.Partial = true
				next.Offset += int64(len(raw))
			}
			break
		}
		next.NoLF = raw[len(raw)-1] != '\n'
		next.Line++
		next.Offset += int64(len(raw))
		if next.Partial {
			next.Partial = false
			if err != nil {
				continue
			}
		}
		if err != nil {
			bad := badLine{Path: next.Path, Number: next.Line, Text: string(raw)}
			if j.skipped[bad] {
				continue
			}
			task.Check(fmt.Errorf("%w：%v", &bad, err))
		}
		sample := seat.TranscriptSample(nativeDoor(), raw)
		if e.Type == "start" || e.Type == "end" || sample != nil {
			if e.Type == "more" {
				e.Type = "meter"
			}
			advance()
			after := next
			cl := chatLine{
				Kind:   e.Type,
				Sample: sample,
				Turn:   e.Turn,
				How:    e.How,
				Pos:    &task.LinePos{Path: path, Line: next.Line - 1, Offset: lineStart},
				after:  &after,
			}
			if e.Type == "start" {
				cl.Knock = j.matchKnockByPrompt(e.Prompt)
			}
			lines = append(lines, cl)
		} else if !next.NoLF {
			inert = raw
		}
	}
	advance()
	return lines, next, false, true, size, more
}

func (j *runner) matchKnockByPrompt(prompt string) int {
	l := j.Gate.Letter
	if l == nil || l.Launch != j.Gate.Launch {
		return 0
	}
	for _, knock := range l.Knocks {
		letter := *l
		letter.Knock = knock
		if seat.Matches(nativeDoor(), prompt, hook.Note(&letter)) {
			return knock
		}
	}
	return 0
}

// 照 docs/files.md 计算当前会话最多读到哪一个字节位置；-1 表示读到头。
func (j *runner) uptoOffset(remaining []inboxItem) int64 {
	here := j.herePath()
	sid := j.Thread
	if here == "" && sid == "" {
		return -1
	}
	curOff := j.Chats[here].Offset
	end := int64(-1)
	away := false
	for _, it := range remaining {
		m := it.msg
		if m.Launch == 0 || m.Op == "plan" || m.Op == "meter" || m.Launch != j.Gate.Launch || !m.SeatGen.Matches(j.Seats["dev"].Gen) {
			continue
		}
		lack := hookLack(m)
		samePath := (m.Path != "" && m.Path == here) || (m.Path == "" && m.Session == sid)
		if !samePath {
			if m.Session != "" && m.Session != sid && m.Op != "stop" && lack == "" {
				away = true
			}
			continue
		}
		if end < 0 {
			// 只按第一条相关消息取分界。后面另有一条缺长度，
			// 不能把已经明确早于当前钩子的记录拖到该钩子之后。
			if m.ChatSize == nil {
				return curOff
			}
			end = *m.ChatSize
		}
		if away && m.Op == "start" && !slices.Contains([]string{"缺少 turn_id 或 prompt_id", "缺少 session_id"}, lack) {
			// 中间离开过又回来：不越过回来以后点名的那一轮。
			if pos := j.findTurnStartOffset(here, m.Turn, curOff, end); pos >= 0 {
				end = pos
			}
		}
	}
	return end
}

func (j *runner) findTurnStartOffset(path, turn string, fromOff, toOff int64) int64 {
	if path == "" || turn == "" || toOff <= fromOff {
		return -1
	}
	f, err := task.OpenFile(path, os.O_RDONLY, 0)
	if err != nil {
		return -1
	}
	defer f.Close()
	noChatReadAhead(f)
	_, err = f.Seek(fromOff, io.SeekStart)
	if err != nil {
		return -1
	}
	buf := make([]byte, min(toOff-fromOff, task.ChatLimit, j.scan.budget/2))
	n, _ := io.ReadFull(f, buf)
	j.scan.budget -= int64(n)
	off := fromOff
	var nativeTurn string
	check := task.ScanCheckpoint()
	for raw := range bytes.Lines(buf[:n]) {
		check()
		if len(raw) == 0 || raw[len(raw)-1] != '\n' {
			break
		}
		if e, err := seat.Decode(nativeDoor(), raw, &nativeTurn); err == nil && e.Turn == turn {
			return off
		}
		off += int64(len(raw))
	}
	return -1
}

func (j *runner) herePath() string {
	return cmp.Or(j.Paths[j.Thread], j.Transcript)
}
