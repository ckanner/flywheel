package e2e

import (
	"encoding/json"
	"os/exec"
	"path"
	"strconv"
	"strings"
	"testing"
	"time"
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

// 交付页、合并的答复、合并以后的现状，说的是同一份：都写出冻结的那一份的指纹（或者它的引用名），不用你去猜交的是哪个。
// 合并以后代码又改了，现状里看得见；交付的那一份仍取得出来。没改以前，不许说变了。
func TestEveryoneNamesTheDeliveredOne(t *testing.T) {
	t.Parallel()
	l := newLab(t, "claude", "none")
	git := func(args ...string) string {
		out, _ := exec.Command("git", append([]string{"-C", l.tree}, args...)...).Output()
		return strings.TrimSpace(string(out))
	}
	line := func() string { // 只看给人看的话；整份现状里本来就有指纹，不算说了
		l.Helper()
		var s struct{ Line, Warning, Problem string }
		l.ok(json.Unmarshal([]byte(read(l.taskDir()+"/state.json")), &s))
		return s.Line + "\n" + s.Warning + "\n" + s.Problem
	}
	l.open()
	page := l.untilWait("deliver")
	was := read(l.tree + "/code.txt")
	refs := strings.Fields(git("for-each-ref", "--format=%(refname)", "refs/fw/"))
	if len(refs) == 0 {
		l.fail("交付页摆出来了，refs/fw/ 底下什么都没有")
	}
	names := func(said string) (ref string) {
		for _, ref := range refs {
			if strings.Contains(said, ref) {
				return ref
			}
			for _, what := range []string{ref, ref + "^{tree}"} {
				if id := git("rev-parse", "--verify", "-q", what); len(id) > 7 && strings.Contains(said, id[:7]) {
					return ref
				}
			}
		}
		return ""
	}
	shown := line()
	code, answer := l.ctl("merge", strconv.Itoa(page))
	if code != 0 {
		l.fail("代码没动，合并该收下：%d %s", code, answer)
	}
	l.user("merge", strconv.Itoa(page))
	l.until("记成已交付", func(s status) bool { return s.Gate.Done })
	l.r5Looks(20)
	after := line()
	for what, said := range map[string]string{"交付页": shown, "合并的答复": answer, "合并以后的现状": after} {
		ref := names(said)
		if ref == "" {
			t.Errorf("%s没写是哪一份：%q；引用有 %v", what, said, refs)
		} else if got := git("show", ref+":code.txt"); got != strings.TrimSpace(was) {
			t.Errorf("%s说的是 %s，取出来是 %q，验过的是 %q", what, ref, got, was)
		}
	}
	if strings.Contains(after, "变") {
		t.Errorf("代码一直没动，现状却说变了：%q", after)
	}
	l.write(l.tree+"/code.txt", "合并以后又改的")
	for end := time.Now().Add(20 * time.Second); !strings.Contains(line(), "变"); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Errorf("合并以后代码又改了，二十秒了现状还没说：%q", line())
			break
		}
	}
	kept := false
	for _, ref := range refs {
		kept = kept || git("show", ref+":code.txt") == strings.TrimSpace(was)
	}
	if !kept {
		t.Error("合并以后又改了代码，交付的那一份从私有引用里取不出来了")
	}
	l.settled()
}
