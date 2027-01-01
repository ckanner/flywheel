package main

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/task"
)

// 干着活复核信箱归谁：系统说读不了，是还没有结论，隔一会儿再看，连着三回才停，停的时候说出文件和系统的原话；
// 读出来了、内容不对或者残缺，就是结论，头一回就停。登记是整份换上去的，没有“正写到一半”这回事。
func TestUnreadableOwnerIsLookedAtAgain(t *testing.T) {
	registry := func() string { return mailDir() + "mailbox.json" }
	place := func() string { return strings.TrimSuffix(task.Home, "/") + "/tasks" }
	closed := func(path func() string) func() func() {
		return func() func() {
			info, err := os.Stat(path())
			task.Must(err)
			task.Must(os.Chmod(path(), 0))
			return func() { task.Must(os.Chmod(path(), info.Mode().Perm())) }
		}
	}
	wrote := func(text string) func() func() {
		return func() func() {
			mine, err := os.ReadFile(registry())
			task.Must(err)
			task.Put(registry(), []byte(text), 0o600)
			return func() { task.Put(registry(), mine, 0o600) }
		}
	}
	for name, c := range map[string]struct {
		spoil func() func()
		looks int // 第几回停
		says  func() []string
	}{
		"登记没权限读":  {closed(registry), 3, func() []string { return []string{registry(), "permission denied"} }},
		"任务目录问不出": {closed(place), 3, func() []string { return []string{task.Dir[:len(task.Dir)-1], "permission denied"} }},
		"登记写了一半":  {wrote(`"17979`), 1, func() []string { return []string{registry()} }},
		"登记是空的":   {wrote(""), 1, func() []string { return []string{registry()} }},
		"登记缺目录":   {wrote(`"1797966512729609000-82830179f255fe7c"`), 1, func() []string { return []string{registry()} }},
		"登记成了别人的": {wrote(`"1797966512729609000-82830179f255fe7c /没有的/tasks/T9"`), 1, func() []string { return []string{"/没有的/tasks/T9"} }},
	} {
		t.Run(name, func(t *testing.T) {
			j := s4Judge(t)
			look := func() bool {
				j.tick()
				time.Sleep(1100 * time.Millisecond) // 两回之间至少隔一秒
				return slices.Contains(j.Held, "mailbox")
			}
			if look() || j.Mailbox != "" {
				t.Fatalf("没摆成要验的样子：还没弄坏就停在信箱上：%s", j.Mailbox)
			}
			for back := range 3 { // 坏一回、两回又好了的，不停，也不攒到下一次
				if back == 0 || back >= c.looks {
					continue
				}
				mend := c.spoil()
				for n := range back {
					if look() {
						mend()
						t.Fatalf("才第 %d 回读不出就停了：%s", n+1, j.Mailbox)
					}
				}
				if mend(); look() {
					t.Fatalf("%d 回读不出以后好了，还是停了：%s", back, j.Mailbox)
				}
			}
			mend := c.spoil()
			stopped := 0
			for n := 1; n <= c.looks && stopped == 0; n++ {
				if look() {
					stopped = n
				}
			}
			if mend(); stopped != c.looks {
				t.Fatalf("该第 %d 回停，实际第 %d 回（0 是没停）：%s", c.looks, stopped, j.Mailbox)
			}
			for _, s := range c.says() {
				if !strings.Contains(j.Mailbox, s) {
					t.Errorf("停下来的话里没有 %q：%s", s, j.Mailbox)
				}
			}
		})
	}
}

// 系统不让读登记，你按放开：不知道是谁的，不放，原样留着；说出文件和系统的原话，叫你修权限或盘，不叫你再按一次 release。
func TestReleaseKeepsWhatCannotBeRead(t *testing.T) {
	j := s4Judge(t)
	j.tick()
	file := mailDir() + "mailbox.json"
	task.Must(os.Chmod(file, 0))
	got, why := releaseMail("release", time.Time{})
	task.Must(os.Chmod(file, 0o600))
	if _, err := os.Stat(file); err != nil || got == "放" {
		t.Fatalf("读不了也放开了：%s，%v", got, err)
	}
	for _, s := range []string{file, "permission denied", "权限", "盘"} {
		if !strings.Contains(why, s) {
			t.Errorf("话里没有 %q：%s", s, why)
		}
	}
	if strings.Contains(why, "fw ctl release") {
		t.Errorf("放不开，还叫人再按 release：%s", why)
	}
}
