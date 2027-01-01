package main

import (
	"crypto/sha256"
	"fmt"
	"io"
	"testing"

	"github.com/ckanner/flywheel/internal/task"
)

func TestAdoptionStoresTheSkippedDigestOnTheResumeEvent(t *testing.T) {
	j := t3Page(t)
	path := j.Transcript
	size := r7Long(t, j, 130)
	r7Copy(path, 6<<20)
	if !r7Until(j, func() bool { return j.Stuck }) {
		t.Fatal("改写后没有停")
	}
	// 此前的位置可能和新记录一样长。不能把旧摘要配给新记录，也不能在重启后才补摘要。
	saveIn(task.Dir+"in/accept.json", task.Message{Op: "resume"})
	for range 8 {
		j.soon()
		r7Look(t, path, func() { j.input(task.Files("in")) })
		if !j.Stuck {
			break
		}
	}
	if j.Stuck || j.Gate.Paused {
		t.Fatalf("继续卡住了：%s", v5Show(j))
	}
	f, err := task.OpenRead(path)
	task.Must(err)
	h := sha256.New()
	_, err = io.Copy(h, f)
	task.Must(err)
	task.Must(f.Close())
	fresh := r5Next(j)
	cur := fresh.Chats[path]
	if cur.Offset != size || cur.Digest != fmt.Sprintf("%x", h.Sum(nil)) {
		t.Fatalf("重放后游标和内容不对应：%+v", cur)
	}
}

func TestEarlierResumeDoesNotAcceptASecondShortReplacement(t *testing.T) {
	j := t3Page(t)
	task.Put(j.Transcript, []byte("first\n"), 0600)
	if !r7Until(j, func() bool { return j.Stuck }) {
		t.Fatal("变短后没有停")
	}
	born := stampNow()
	task.Put(j.Transcript, []byte("other\n"), 0600)
	saveIn(task.Dir+"in/early.json", bornAt(task.Message{Op: "resume"}, born))
	j.soon()
	j.input(task.Files("in"))
	if !j.Stuck || !j.Gate.Paused {
		t.Fatal("同样短的另一份记录被早按的继续放过了")
	}
	g5Resume(t, j)
	if j.Stuck || j.Gate.Paused || j.Chats[j.Transcript].Offset != 6 {
		t.Fatalf("看过新记录后还在等：%s", v5Show(j))
	}
	s4Same(t, j)
}

func TestResumeAfterSwitchUsesOnlyTheCurrentTranscript(t *testing.T) {
	j := t3Page(t)
	t3Hook(j, task.Message{Op: "session", Session: "s1"})
	old := j.Transcript
	before := j.Chats[old]
	r7Swap(t, j, "the replacement file is longer than the new session\n")
	next := task.Dir + "second"
	task.Put(next, nil, 0600)
	j.Transcript = next
	t3Hook(j, task.Message{Op: "session", Session: "s2", Source: "clear"})
	if j.herePath() != next || !j.Stuck {
		t.Fatalf("没换到新记录：%s", v5Show(j))
	}
	g5Resume(t, j)
	if j.Stuck || j.Chats[next].Offset != 0 || j.Chats[old] != before {
		t.Fatalf("错误地把上一会话的记录当成现在这份：%+v", j.Chats)
	}
	v6Line(t, next, `{"type":"start","turn":"new","prompt":"继续"}`)
	if !v6Until(j, func() bool { return j.Turn == "new" }) {
		t.Fatal("新会话的首轮没有读到")
	}
}
