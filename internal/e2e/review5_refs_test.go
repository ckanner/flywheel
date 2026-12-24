package e2e

import (
	"os/exec"
	"path"
	"strings"
	"testing"
)

// 换下来的候选，引用还没删，裁判就没了：下一任恢复的时候补扫，删掉它。
// 交付页认的那一份、别的一件的引用，都不许碰。
func TestLeftoverRefIsSweptOnRecovery(t *testing.T) {
	t.Parallel()
	l := newLab(t, "claude", "none")
	git := func(args ...string) string {
		l.Helper()
		out, err := exec.Command("git", append([]string{"-C", l.tree}, args...)...).CombinedOutput()
		if err != nil {
			l.fail("git %v：%v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	refs := func() map[string]string {
		all := map[string]string{}
		for line := range strings.Lines(git("for-each-ref", "--format=%(refname) %(objectname)", "refs/fw/")) {
			name, id, _ := strings.Cut(strings.TrimSpace(line), " ")
			all[name] = id
		}
		return all
	}
	l.book("turn", rule{"when": "start 1", "code": "甲"}, rule{"when": "fix 意见1", "code": "乙"})
	l.book("check", rule{"when": "甲|", "times": 1, "hold": "查着"})
	l.book("review", rule{"when": "甲|", "open": []string{"意见1"}})
	l.open()
	l.untilLog("查着", 1, holding("查着"))
	old := refs() // 正查着的这一份，冻结时就该固定好
	if len(old) == 0 {
		l.fail("候选已经冻结、正在查，refs/fw/ 底下什么都没有")
	}
	l.release("查着")
	l.untilWait("deliver")
	now := map[string]string{}
	l.poll("只剩交付页认的那一份", func() bool {
		now = refs()
		for name, id := range old {
			if now[name] == id {
				return false
			}
		}
		return len(now) != 0
	})
	for name, id := range old {
		if now[name] != "" {
			t.Skipf("换候选用的是同一个名字 %s，留不下换下来的那一份", name)
		}
		git("update-ref", name, id)
		other := "refs/fw/another/" + path.Base(name) // 别的一件正用着的
		git("update-ref", other, id)
		now[other] = id
	}
	l.killJudge()
	l.poll("恢复的时候补扫，删掉换下来的那一份", func() bool {
		all := refs()
		for name := range old {
			if all[name] != "" {
				return false
			}
		}
		return true
	})
	all := refs()
	for name, id := range now {
		if all[name] != id {
			t.Errorf("%s 不是没人用的候选，也没了；现在有 %v", name, all)
		}
	}
	l.merge(expect{})
	l.settled()
}
