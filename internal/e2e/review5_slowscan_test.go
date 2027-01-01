package e2e

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// r5SlowContent 让“从内容算”变慢、平常那一眼照旧快：仓库自己配一个内容过滤器，slow 这个文件在，读 code.txt 就停着，等它没了再往下走。
// 平常那一眼凭文件时间沿用旧的，不读内容，碰不到它。开任务以前叫；返回的 ready 等到平常那一眼真的不再读内容。
func (l *lab) r5SlowContent() (slow string, stuck func() bool, ready func()) {
	l.Helper()
	slow = l.dir + "/slow"
	reads, script := l.dir+"/reads", l.dir+"/clean.sh"
	l.write(script, "#!/bin/sh\necho x >> '"+reads+"'\nif test -e '"+slow+"'; then echo x >> '"+slow+".seen'; n=0; while test -e '"+slow+"' && test $n -lt 500; do sleep 0.1; n=$((n+1)); done; fi\nexec cat\n")
	l.ok(os.Chmod(script, 0o700))
	l.ok(os.MkdirAll(l.tree+"/.git/info", 0o700))
	l.write(l.tree+"/.git/info/attributes", "code.txt filter=slow\n")
	l.ok(exec.Command("git", "-C", l.tree, "config", "filter.slow.clean", script).Run())
	l.spec["ms"].(map[string]int)["git"] = 60000
	l.Cleanup(func() { os.Remove(slow) })
	return slow, func() bool { return read(slow+".seen") != "" }, func() {
		l.Helper()
		old := time.Unix(1700000000, 0) // 早就写好的文件，平常那一眼用不着读
		l.ok(os.Chtimes(l.tree+"/code.txt", old, old))
		l.r4Steps()
		looks := func() int { return strings.Count(read(l.home+"/writes.log"), " git git<") }
		n, from := -1, 0
		l.poll("平常那一眼不再读内容", func() bool {
			if now := len(read(reads)); now != n {
				n, from = now, looks()
			}
			return looks() > from+20 // 又看了好几眼，一次都没读
		})
	}
}

// 原则一其余：大仓库上从内容算一遍指纹可以比 ctl 等的十秒还长。那时不许只说一句“没等到答复”：
// 要说正在核对内容，信留着；现状里也看得见；核对完只判一次，不用人再敲一遍。
func TestSlowContentCheckIsSaid(t *testing.T) {
	for _, door := range []string{"claude", "codex"} {
		t.Run(door, func(t *testing.T) {
			l := newLab(t, door, "none")
			slow, stuck, ready := l.r5SlowContent()
			l.open()
			id := l.untilWait("deliver")
			ready()
			saying := func() bool {
				var state struct{ Line, Warning string }
				l.ok(json.Unmarshal([]byte(read(l.taskDir()+"/state.json")), &state))
				return strings.Contains(state.Line+state.Warning, "正在核对")
			}
			l.poll("没在核对的时候，现状不说在核对", func() bool { return !saying() })
			l.write(slow, "")
			code, out := l.ctl("merge", strconv.Itoa(id))
			if !stuck() {
				l.fail("合并没有从内容核对：退出 %d：%s", code, out)
			}
			if code != 5 {
				l.fail("内容还没核对完，合并该等不到答复、退出 5，退出的是 %d：%s", code, out)
			}
			l.checkMergeTimeout(out)
			if !strings.Contains(out, "正在核对") {
				t.Errorf("还在核对内容，合并的答复没说：%s", out)
			}
			if !saying() {
				t.Errorf("还在核对内容，现状没说：%s", read(l.taskDir()+"/state.json"))
			}
			if letters, _ := filepath.Glob(l.taskDir() + "/in/*.json"); len(letters) != 1 {
				t.Errorf("还没判的那封信该留着，收件夹里有 %v", letters)
			}
			l.ok(os.Remove(slow))
			l.poll("核对完，那一次合并自己办成", func() bool {
				s, ok := l.tryState()
				return ok && s.Gate.Done && !saying()
			})
			if n := strings.Count(read(l.taskDir()+"/events.jsonl"), `"ctl.merge"`); n != 1 {
				t.Errorf("一次合并判了 %d 回", n)
			}
		})
	}
}

// 低频核对正慢着，你按暂停：不用等它核对完。
func TestPauseDoesNotWaitForContentRefresh(t *testing.T) {
	l := newLab(t, "claude", "none")
	slow, stuck, ready := l.r5SlowContent()
	l.spec["ms"].(map[string]int)["refresh"] = 10000
	l.open()
	l.untilWait("deliver")
	ready()
	l.write(slow, "")
	l.poll("低频核对停在读内容上", stuck)
	l.must("pause")
	l.until("停住了", func(s status) bool { return s.Gate.Paused })
	l.ok(os.Remove(slow))
	l.settled()
}
