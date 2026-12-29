package e2e

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

// 让清组已经查明的原因晚于 Stop 的期限才交给后台任务。
// 先报超时。同一次暂停要补全组号、进程和原因，已经继续了则不能拿旧结果再停一次。
func TestLateJobCleanupDetails(t *testing.T) {
	const signal = "if err := r.Leader.Kill(true, end); err != nil {"
	fw := stubbornFwWith(t, "late-detail", map[string][2]string{"internal/proc/job.go": {signal, signal + `
		path := os.Getenv("FW_HOME") + "/delay-detail"
		for end := time.Now().Add(90*time.Second); time.Now().Before(end); time.Sleep(10*time.Millisecond) {
			if _, e := os.Stat(path); os.IsNotExist(e) {
				break
			}
		}
		if err := os.WriteFile(path+".returned", []byte("ok"), 0600); err != nil {
			panic(err)
		}
`}})
	for _, resume := range []bool{false, true} {
		t.Run(map[bool]string{false: "原暂停", true: "已经继续"}[resume], func(t *testing.T) {
			doors(t, func(t *testing.T, l *lab) {
				miss := l.useStubbornFw(fw)
				l.book("turn", rule{"when": "start 1", "code": "甲"})
				l.book("check", rule{"when": "", "times": 1, "hold": "收不动"})
				path := l.home + "/delay-detail"
				l.write(path, "")
				l.open()
				l.untilLog("开始检查", 1, holding("收不动"))
				check := l.find1(func(e entry) bool { return e.Ev == "job" })
				miss("ignored", check)
				l.must("pause")
				l.until("停止超时，原工作未放行", func(s status) bool {
					return s.NeedsYou && slices.Contains(s.Held, "jobs") && strings.Contains(read(l.taskDir()+"/state.json"), "worker 和输出收尾超时")
				})
				if read(path+".returned") != "" || len(remains(check)) == 0 || l.cleanups() != 1 {
					l.fail("没摆成：错误没有扣住，或这一组已经收妥")
				}
				type moment struct {
					Boot string
					Born int64
				}
				pause := func() (string, moment) {
					var disk struct {
						Problem string
						HeldAt  map[string]moment
					}
					l.ok(json.Unmarshal([]byte(read(l.taskDir()+"/state.json")), &disk))
					return disk.Problem, disk.HeldAt["jobs"]
				}
				timeout, since := pause()
				if since.Boot == "" || since.Born <= 0 {
					l.fail("没有记录清理暂停的时刻")
				}
				retry := func() {
					l.ok(os.Remove(l.home + "/unkillable"))
					l.must("resume")
					l.release("收不动")
				}
				if resume {
					retry()
					l.untilWait("deliver")
				}
				if read(path+".returned") != "" {
					l.fail("没摆成：放行前已经返回了清理结果")
				}
				l.ok(os.Remove(path))
				l.poll("清组的结果送回", func() bool { return read(path+".returned") == "ok" })
				if !resume {
					l.poll("补上未退出的组、进程、原因", func() bool { return l.saysWhy(check.Pgid, check.Pid, "ignored") })
					updated, held := pause()
					if held != since || !strings.HasPrefix(updated, timeout+"\n") || l.cleanups() != 2 || l.count(ev("job")) != 1 {
						l.fail("补充原因时改变暂停、覆盖超时、重复报告或另起工作：%s", updated)
					}
					retry()
				}
				l.merge(expect{})
				if want := map[bool]int{false: 2, true: 1}[resume]; l.cleanups() != want {
					l.fail("清理问题应报告 %d 次，实际 %d 次", want, l.cleanups())
				}
			})
		})
	}
}
