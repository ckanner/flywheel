package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ckanner/flywheel/internal/task"
)

// A delivery page survives a client restart. Require the new process
// to actually resume the old conversation and announce that session.
func (l *lab) resumedFrom(old entry) {
	l.Helper()
	next := l.r5Client(old)
	if !next.Resumed || !next.History || next.Session != old.Session {
		l.fail("重开没有接着原会话：%q → %q", old.Session, next.Session)
	}
	l.poll("裁判记下续接钩子", func() bool {
		return l.s5Events("hook.session") == 2 && l.client("dev").Pid == next.Pid
	})
}

const resumeQuietMS = 15000

// Hold only the replacement client, before it can post SessionStart.
// Make the quiet window longer than ctl's ten seconds so the overlap
// cannot be lost on a fast machine.
func (l *lab) delayResumeHook() {
	l.spec["ms"].(map[string]int)["quiet"] = resumeQuietMS
	dev := l.spec["dev"].(map[string]any)
	cmd := dev["command"].([]string)
	const hold = `
if test -e "$1"; then
  echo waiting > "$1.seen"
  while test -e "$1"; do sleep 0.05; done
fi
shift
exec "$@"`
	dev["command"] = append([]string{"/bin/sh", "-c", hold, "hold-resume", l.dir + "/hold-resume"}, cmd...)
	l.Cleanup(func() { os.Remove(l.dir + "/hold-resume") })
}

func (l *lab) checkMergeTimeout(out string) {
	l.Helper()
	for _, want := range []string{"已满 10 秒", "原请求仍可能生效", task.Ctl("state", l.task, l.home)} {
		if !strings.Contains(out, want) {
			l.Errorf("合并尚未确认，答复缺 %q：%s", want, out)
		}
	}
}

// Press merge just once before the hook. The command must time out,
// the same letter must stay queued, and it must subsequently win once.
func (l *lab) mergeBeforeResumeHook(old entry) {
	l.Helper()
	flag := l.dir + "/hold-resume"
	l.poll("续接等着报到", func() bool { return read(flag+".seen") != "" })
	page := strconv.Itoa(l.untilWait("deliver"))
	if l.s5Events("hook.session") != 1 {
		l.fail("没摆成：续接提前报到了")
	}
	started := time.Now()
	wait := l.later("merge", l.task, page)
	l.poll("合并先到", func() bool {
		return strings.Contains(read(l.taskDir()+"/events.jsonl"), `"Kind":"page.at"`)
	})
	files, err := filepath.Glob(l.taskDir() + "/in/*.json")
	l.ok(err)
	if len(files) != 1 {
		l.fail("合并应该恰好投了一封信：%v", files)
	}
	letter := read(files[0])
	var msg struct {
		Op   string
		Args []string
	}
	l.ok(json.Unmarshal([]byte(letter), &msg))
	if msg.Op != "merge" || !slices.Equal(msg.Args, []string{page}) {
		l.fail("投的不是原页合并请求：%+v", msg)
	}
	released := task.Awake()
	l.ok(os.Remove(flag))
	code, out := wait()
	if code != 5 || time.Since(started) < 10*time.Second || !strings.Contains(out, "尚未收到答复") {
		l.fail("合并应等满期限仍未确认，退出 %d：%s", code, out)
	}
	l.checkMergeTimeout(out)
	if !strings.Contains(out, "这一步已用") {
		l.Errorf("应区分步骤用时和命令等待时间：%s", out)
	}
	if read(files[0]) != letter || l.s5Events("ctl.merge") != 0 || l.state().Gate.Done {
		l.fail("安静以前不能收下，原信应仍在收件夹：%v", files)
	}
	l.resumedFrom(old)
	l.until("原合并办成", func(s status) bool { return s.Gate.Done })
	if task.Awake()-released < resumeQuietMS {
		l.fail("等不满续接后的安静期就合并了")
	}
	id := filepath.Base(files[0])
	l.poll("原信办完，答复留下", func() bool {
		_, err := os.Stat(files[0])
		reply := read(l.taskDir() + "/out/" + id)
		return os.IsNotExist(err) && strings.TrimSpace(reply) == `""`
	})
	if l.s5Events("ctl.merge") != 1 || !l.mergesTaken(page)[id] {
		l.fail("应只按原信合并一次")
	}
	l.user("merge", page)
	l.settled()
	l.verify(expect{})
}
