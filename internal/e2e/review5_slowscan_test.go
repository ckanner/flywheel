package e2e

import (
	"encoding/json"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// 原则一其余：大仓库上从内容算一遍指纹可以比 ctl 等的十秒还长。那时不许只说一句“没等到答复”：
// 要说正在核对内容，信留着；现状里也看得见；核对完只判一次，不用人再敲一遍。
func TestSlowContentCheckIsSaid(t *testing.T) {
	for _, door := range []string{"claude", "codex"} {
		t.Run(door, func(t *testing.T) {
			l := newLab(t, door, "none")
			real, err := exec.LookPath("git")
			l.ok(err)
			l.ok(os.MkdirAll(l.dir+"/bin", 0o700))
			l.ok(os.WriteFile(l.dir+"/bin/git", []byte("#!/bin/sh\ncase \" $* \" in *' write-tree '*) test -e '"+l.dir+"/slow' && { echo x >> '"+l.dir+"/scans'; sleep 13; } ;; esac\nexec '"+real+"' \"$@\"\n"), 0o700))
			l.spec["ms"].(map[string]int)["git"] = 30000
			l.open()
			id := l.untilWait("deliver")
			l.write(l.dir+"/slow", "")
			start := time.Now()
			code, out := l.ctl("merge", strconv.Itoa(id))
			if took := time.Since(start); code != 5 || took < 9*time.Second {
				l.fail("没摆成：核对要 13 秒，合并用了 %v，退出 %d：%s", took, code, out)
			}
			if !strings.Contains(out, "正在核对") {
				t.Errorf("还在核对内容，合并的答复没说：%s", out)
			}
			var state struct{ Line, Warning string }
			l.ok(json.Unmarshal([]byte(read(l.taskDir()+"/state.json")), &state))
			if !strings.Contains(state.Line+state.Warning, "正在核对") {
				t.Errorf("还在核对内容，现状没说：%+v", state)
			}
			l.ok(os.Remove(l.dir + "/slow"))
			l.poll("核对完，那一次合并自己办成", func() bool {
				s, ok := l.tryState()
				return ok && s.Gate.Done
			})
			if n := strings.Count(read(l.taskDir()+"/events.jsonl"), `"ctl.merge"`); n != 1 {
				t.Errorf("一次合并判了 %d 回", n)
			}
		})
	}
}
