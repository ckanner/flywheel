package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/ckanner/flywheel/internal/task"
)

// 问题和申诉归这一次启动，不归哪个会话；办没办过只认那一份文件的身份，编号只是标签。

func statRequest(name string) (*task.FileID, error) {
	path := task.Mail(name + ".json")
	info, err := task.Stat(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	fid := task.FileIDOf(info)
	return &fid, nil
}

// 同一个句柄读完并复核路径身份，防止读到改写一半的文件。
func readRequestFile(name string, used map[string]bool) (*task.Request, *task.FileID, bool) {
	path := task.Mail(name + ".json")
	f, err := task.OpenFile(path, os.O_RDONLY, 0)
	if os.IsNotExist(err) {
		return nil, nil, false
	}
	task.Check(err)
	defer f.Close()
	info, err := f.Stat()
	task.Check(err)
	if !info.Mode().IsRegular() {
		task.Check(&os.PathError{Op: "读取", Path: path, Err: fmt.Errorf("不是普通文件")})
	}
	fid := task.FileIDOf(info)
	if used[fid.String()] {
		return nil, &fid, false
	}
	const limit = 16 << 20
	if info.Size() > limit {
		task.Check(&os.PathError{Op: "读取", Path: path, Err: fmt.Errorf("超过 %d 字节", limit)})
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	task.Check(err)
	if len(b) > limit {
		task.Check(&os.PathError{Op: "读取", Path: path, Err: fmt.Errorf("超过 %d 字节", limit)})
	}
	after, err := task.Stat(path)
	if err != nil || task.FileIDOf(after) != fid {
		task.Check(&os.PathError{Op: "读取", Path: path, Err: fmt.Errorf("读取期间文件已变更，等待重读")})
	}
	var q task.Request
	if err := task.DecodeInput(b, &q); err != nil {
		task.Check(&os.PathError{Op: "解析", Path: path, Err: err})
	}
	invalid := func(why string) {
		task.Check(&os.PathError{Op: "读取", Path: path, Err: fmt.Errorf("编号 %q：%s", q.ID, why)})
	}
	if strings.TrimSpace(q.ID) == "" {
		invalid("缺少 id")
	}
	if q.Contract < 1 {
		invalid("缺少有效的 contract")
	}
	if name == "question" {
		if strings.TrimSpace(q.Question) == "" {
			invalid("缺少 question")
		}
		keys := map[string]bool{}
		for _, o := range q.Options {
			if strings.TrimSpace(o.Key) == "" || keys[o.Key] || strings.TrimSpace(o.Text) == "" || (o.Kind != "choice" && o.Kind != "contract" && o.Kind != "hold") {
				invalid("选项缺少有效的 key、text、kind 或 key 重复")
			}
			keys[o.Key] = true
		}
		if q.Recommend != "" && !keys[q.Recommend] {
			invalid("recommend 对不上选项")
		}
	} else if strings.TrimSpace(q.Issue) == "" {
		invalid("缺少 issue")
	} else if strings.TrimSpace(q.Evidence) == "" {
		invalid("缺少 evidence")
	}
	return &q, &fid, true
}

// 只看文件在不在、办没办过，不解码内容；查不出时抛 Unclear，结轮和收件都要等。
func pendingRequestFile(s *task.State, name string) bool {
	fid, err := statRequest(name)
	task.Check(err)
	return fid != nil && !s.UsedFiles[fid.String()]
}

func (j *runner) hasPendingRequest() bool {
	if j.Mailbox != "" {
		return false
	}
	var has bool
	j.withMail(func() {
		has = pendingRequestFile(j.State, "question") || pendingRequestFile(j.State, "dispute")
	})
	return has
}

func (j *runner) mailBlind() bool {
	if j.Mailbox != "" {
		return false
	}
	err := task.Try(func() {
		j.withMail(func() {
			_, e1 := statRequest("question")
			task.Check(e1)
			_, e2 := statRequest("dispute")
			task.Check(e2)
		})
	})
	if err != nil {
		j.result("信箱", err)
		return true
	}
	return false
}

// Unread 每一眼现算：交付页摆着、未隔离、且那份文件在盘上还没办过，不解码内容。
func (j *runner) computeUnread() []string {
	files, err := j.readUnread()
	if err != nil {
		// 没核对到目录时保留上一眼的提示，不能把读失败当成文件已撤回。
		return j.Unread
	}
	return files
}

func (j *runner) readUnread() ([]string, error) {
	if j.Gate.Wait == nil || j.Gate.Wait.Kind != "deliver" || j.Isolated || j.Mailbox != "" {
		return nil, nil
	}
	var hasQ, hasD bool
	err := task.Try(func() {
		j.withMail(func() {
			hasQ = pendingRequestFile(j.State, "question")
			hasD = pendingRequestFile(j.State, "dispute")
		})
	})
	return unreadFiles(j.Gate.Wait, j.Isolated, hasQ, hasD), err
}

func (j *runner) pendingDispute() bool {
	return j.Dispute.ID != "" && j.DisputeFile != nil && !j.UsedFiles[j.DisputeFile.String()]
}

func (j *runner) betweenSessions() bool {
	return j.Isolated || (j.Gate.Launch > 1 && j.Boundary < j.Gate.Launch)
}

// 交付页/等待/暂停等不能读内容的时候，只看核对中的申诉文件换没换。
func (j *runner) checkDisputeFile(canDecode bool) {
	if !j.pendingDispute() || j.Mailbox != "" || j.betweenSessions() {
		return
	}
	var fid *task.FileID
	var err error
	j.withMail(func() {
		fid, err = statRequest("dispute")
	})
	if err != nil {
		return
	}
	if fid != nil && *fid == *j.DisputeFile {
		return
	}
	oldID, proof := j.Dispute.ID, j.Proof
	var newID string
	if fid != nil && canDecode && !j.UsedFiles[fid.String()] {
		_ = task.Try(func() {
			j.withMail(func() {
				if q, _, ok := readRequestFile("dispute", j.UsedFiles); ok && q != nil {
					newID = q.ID
				}
			})
		})
	}
	if j.Stage == "verify" {
		j.cancel()
	}
	j.record("dispute.replaced", facts{ID: oldID, Problem: proof, Refusal: newID})
}

// 坏了的问题/申诉文件重写或挪走后，只解除它自己引起的那一项 read 停。
func (j *runner) checkBadFiles() {
	if len(j.BadFiles) == 0 || j.Mailbox != "" {
		return
	}
	for path, oldFID := range j.BadFiles {
		name := strings.TrimSuffix(strings.TrimPrefix(path, task.Mail("")), ".json")
		if name != "question" && name != "dispute" {
			continue
		}
		var fid *task.FileID
		var err error
		j.withMail(func() {
			fid, err = statRequest(name)
		})
		if err != nil {
			continue
		}
		if fid == nil {
			j.record("readable", facts{ID: path})
			continue
		}
		if *fid == oldFID {
			continue
		}
		// 改写了：只有新文件真的读得懂才算恢复；还在等待时仅看是否可读，不误报。
		if j.UsedFiles[fid.String()] {
			j.record("readable", facts{ID: path})
			continue
		}
		if readErr := task.Try(func() {
			j.withMail(func() { readRequestFile(name, j.UsedFiles) })
		}); readErr == nil {
			j.record("readable", facts{ID: path})
		} else {
			m := nowMoment()
			j.record("unreadable", facts{ID: readErr.Error(), BadFile: fid, Source: path, Moment: &m})
		}
	}
}

// 在旧组核空后、启动新客户端前，拍下盘上两份请求身份记作已退，不解码内容。
func (j *runner) commitBoundary() bool {
	if j.Boundary >= j.Gate.Launch {
		return true
	}
	var qf, df *task.FileID
	err := task.Try(func() {
		j.withMail(func() {
			var e1, e2 error
			qf, e1 = statRequest("question")
			task.Check(e1)
			df, e2 = statRequest("dispute")
			task.Check(e2)
		})
	})
	if err != nil {
		j.result("信箱", err)
		return false
	}
	j.record("boundary", facts{QuestionFile: qf, DisputeFile: df, Letter: j.Gate.Launch})
	return true
}

func (j *runner) readRequests(d *facts) {
	if j.betweenSessions() {
		return
	}
	// 先核对在办申诉的文件有没有被改写或挪走。
	canDecode := j.Gate.Wait == nil && !j.Gate.Paused && !j.Gate.Quota && j.Session == "idle"
	j.checkDisputeFile(canDecode)
	if !canDecode {
		return
	}
	j.readFiles(d)
	// 文件可能已被下一条申诉替换，先把核对中的这一条办完。
	if j.pendingDispute() {
		current, fid := j.Dispute, *j.DisputeFile
		d.Dispute, d.DisputeFile = &current, &fid
	}
}

func (j *runner) readFiles(d *facts) {
	j.withMail(func() {
		d.Question, d.QuestionFile, _ = readRequestFile("question", j.UsedFiles)
		d.Dispute, d.DisputeFile, _ = readRequestFile("dispute", j.UsedFiles)
	})
}

func (j *runner) retireRequests(d facts) {
	if j.UsedFiles == nil {
		j.UsedFiles = map[string]bool{}
	}
	if d.QuestionFile != nil {
		j.UsedFiles[d.QuestionFile.String()] = true
	}
	if d.DisputeFile != nil {
		j.UsedFiles[d.DisputeFile.String()] = true
	}
	j.Question, j.QuestionFile = task.Request{}, nil
	j.Dispute, j.DisputeFile, j.DisputeKey, j.Proof = task.Request{}, nil, nil, ""
	if j.Stage == "verify" {
		j.Stage = ""
	}
}
