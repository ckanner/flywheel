package proc

import (
	"testing"

	"github.com/ckanner/flywheel/internal/task"
)

// 停下以后按了一条新的找回（b），父进程放开、已经死了两次，都死在裁判认到它以前：流水里最后一条还是上回那条 a。
// 这时父进程换了一个。b 已经用过，再死一次就满三次，该停；不能拿 a 又清一遍，也不能把 b 再当成新的。
func TestANewParentDoesNotCountAnOldRequestAgain(t *testing.T) {
	s3Home(t, "s3-fail")
	task.Put(task.Dir+"events.jsonl", []byte(`{"Seq":1,"At":1,"Kind":"user.retry","Data":{"ID":"a.json","Retry":"a.json"}}`+"\n"), 0o600)
	task.Save(task.Dir+"failure.json", Failure{Role: "judge", Phase: "运行裁判", Reason: "坏了", At: task.Now(), Count: 2, Retry: "b.json"})
	task.Save(task.Dir+"in/b.json", task.Message{Op: "find"})
	parent := s3Run(t)
	waitFor(t, func() bool { return s3Failure(t).Held })
	r5Beats(t, parent, 25)
	if f := s3Failure(t); s3Starts() != 1 || f.Count != 3 {
		t.Fatalf("已经连着死了两次，再死一次就该停：又起了 %d 次，%+v", s3Starts(), f)
	}
}
