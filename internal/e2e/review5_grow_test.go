package e2e

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// 原则八：只增不减的东西，都有人收，都有上限。不一样一样地点名：一件事来来回回很多轮以后，再来几轮，
// 任务目录里除了流水变长，别的都不该再多。多出来的是哪一类，就说哪一类。

var r5Digits = regexp.MustCompile(`[0-9a-f]{8,}|[0-9]+`)

// r5Kinds 把编号抹掉，数每一类有几个。临时文件转眼就没了，等它静下来再数。
func r5Kinds(dir string) map[string]int {
	kinds := map[string]int{}
	filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == dir {
			return nil
		}
		name, _ := filepath.Rel(dir, path)
		if d.IsDir() {
			name += "/"
		}
		kinds[r5Digits.ReplaceAllString(name, "#")]++
		if d.IsDir() && d.Name() == "tree" { // 整份副本算一个，不往里数
			return filepath.SkipDir
		}
		return nil
	})
	return kinds
}

func TestNothingGrowsWithEveryRound(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		turns := []rule{{"when": "start 1", "code": "甲"}}
		for i := range 10 { // 每回改成不一样的，不然算没改
			turns = append(turns, rule{"when": "rework", "times": 1, "code": "改" + strconv.Itoa(i)})
		}
		l.book("turn", turns...)
		l.spec["keep"] = 3 // 做完的各留三份：五轮早就留满了
		l.open()
		var counts []map[string]int
		var sizes []int64
		rounds := 0
		for _, upto := range []int{6, 10} {
			for ; rounds < upto; rounds++ {
				page := l.untilWait("deliver")
				l.do("rework", strconv.Itoa(page), "再改一点")
				next := l.until("换了一页", func(s status) bool { return s.wait() == "deliver" && s.Gate.Wait.ID != page }).Gate.Wait.ID
				l.ackAll(next)
			}
			l.untilWait("deliver")
			var last map[string]int
			l.poll("目录静下来", func() bool {
				now := r5Kinds(l.taskDir())
				same := maps.Equal(now, last)
				last = now
				return same
			})
			i, err := os.Stat(l.taskDir() + "/state.json")
			l.ok(err)
			counts, sizes = append(counts, last), append(sizes, i.Size())
		}
		var grew []string
		for _, kind := range slices.Sorted(maps.Keys(counts[1])) {
			if was, now := counts[0][kind], counts[1][kind]; now > was {
				grew = append(grew, kind+" "+strconv.Itoa(was)+"→"+strconv.Itoa(now))
			}
		}
		if len(grew) > 0 {
			l.Errorf("又来了 4 轮，这几类还在一直多：\n  %s", grew)
		}
		if sizes[1] > sizes[0]+sizes[0]/20 {
			l.Errorf("又来了 4 轮，现状从 %d 字节长到 %d 字节：历史该在流水里，不该在现状里", sizes[0], sizes[1])
		}
		if n := counts[1]["rounds/#/"]; n < 3 || n > 3+2 { // 三份，外加眼前这一页的和正在收的
			l.Errorf("配的是留三份，rounds/ 里有 %d 份", n)
		}
		l.merge(expect{})
	})
}

// 停掉以后没有下一眼了，最后一次就得收干净：检查的副本、排队敲门的目录、问在不在的条子、临时文件，一样不剩。
func TestStopLeavesNoScraps(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.oneReturn()
		l.open()
		l.untilWait("deliver")
		l.must("find") // 问一次在不在，留得下条子
		l.must("stop")
		l.poll("都退了", l.noRun)
		scraps := regexp.MustCompile(`(^|/)tree/$|^queue/.|^in/probe/.|^out/probe/.|\.tmp$|\.wake$|^wait/.|^dev-guard-#\.out$`)
		var left []string
		for kind, n := range r5Kinds(l.taskDir()) {
			if scraps.MatchString(kind) {
				left = append(left, kind+" "+strconv.Itoa(n))
			}
		}
		slices.Sort(left)
		if len(left) > 0 {
			l.Errorf("停干净了，还剩这些没人收：\n  %s", left)
		}
		l.settled()
	})
}

// 放开过的信箱也留最近 keep 份。更旧的，登记的那一件确认已经不在干活才收；说不清的一份不动，超过了就说有几份、在哪儿。
func TestReleasedMailboxesAreKeptByCount(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		work, homes := l.tree+"/.fw/", l.dir+"/别处/tasks/"
		alive := homes + "看不清"
		put := func(path, text string) {
			l.ok(os.MkdirAll(filepath.Dir(path), 0o700))
			l.write(path, text)
		}
		put(alive+"/state.json", `{"gate":{"Launch":1}}`)
		plant := func(name, box string) string { // 按放开的先后摆，一份比一份晚
			put(work+"摆着/mailbox.json", box)
			put(work+"摆着/inbox/1.md", name)
			l.ok(os.Rename(work+"摆着", work+"released-"+name))
			time.Sleep(20 * time.Millisecond)
			return work + "released-" + name
		}
		old := []string{plant("a-gone", "aaaaaaaa "+homes+"没了甲"), plant("b-gone", "bbbbbbbb "+homes+"没了乙")}
		unsure := []string{plant("c-half", "ccccc"), plant("d-hidden", "dddddddd "+alive)}
		l.ok(os.Chmod(alive, 0)) // 还在不在干活，看不见
		l.Cleanup(func() { os.Chmod(alive, 0o700) })
		young := []string{plant("e-gone", "eeeeeeee "+homes+"没了丙"), plant("f-gone", "ffffffff "+homes+"没了丁")}
		theirs := map[string]string{work + "使用者自己的.txt": "别动", work + "released.txt": "也别动", l.tree + "/released-x/mailbox.json": "aaaaaaaa " + homes + "没了甲"}
		for path, text := range theirs {
			put(path, text)
		}
		there := func(path string) bool { _, err := os.Lstat(path); return err == nil }
		check := func(when string, gone, kept []string) {
			l.Helper()
			for _, dir := range gone {
				if there(dir) {
					l.Errorf("%s：%s 比最近两份旧，那一件也确实没有了，还没收", when, filepath.Base(dir))
				}
			}
			for _, dir := range kept {
				if !there(dir+"/inbox/1.md") || !there(dir+"/mailbox.json") {
					l.Errorf("%s：%s 不该动", when, filepath.Base(dir))
				}
			}
			for path, text := range theirs {
				if read(path) != text {
					l.Errorf("%s：动了 %s", when, path)
				}
			}
		}
		l.spec["keep"] = 2
		l.oneReturn()
		l.open()
		l.untilWait("deliver")
		check("干活的时候", old, slices.Concat(unsure, young))
		if says := l.r5Says(); !strings.Contains(says, work) || !regexp.MustCompile(`4 ?份`).MatchString(says) {
			l.Errorf("超过两份、又不敢收，该说有 4 份、在 %s：%s", work, says)
		}
		l.must("stop")
		l.poll("都退了", l.noRun)
		check("停了以后", append(old, young[0]), append(unsure, young[1]))
		if all := r5Released(l); len(all) != 4 {
			l.Errorf("停了以后，该剩说不清的两份、最近的两份（自己刚放开的算一份），实际 %v", all)
		}
	})
}

// 现状或者提示里点了名的文件，不许被 keep 收掉：叫人去看，人去了却没有。
func TestNamedOutputIsNotCollected(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "code": "甲"})
		l.book("check", rule{"when": "甲|", "times": 1, "garbage": "half"}, rule{"when": "甲|", "times": 1, "garbage": "empty"})
		l.spec["keep"] = 1
		l.open()
		l.until("停下来找你", func(s status) bool { return slices.Contains(s.Held, "jobs") })
		path := regexp.MustCompile(regexp.QuoteMeta(l.taskDir()) + `/rounds/[0-9A-Za-z_./-]+`)
		named := path.FindAllString(l.r5Says(), -1)
		if len(named) == 0 {
			l.fail("停下来找你，没点名去看哪一份输出：%s", l.r5Says())
		}
		broken, _ := filepath.Glob(l.taskDir() + "/rounds/*/check-*/out") // 两次没跑成的
		if len(broken) != 2 {
			l.fail("没摆成：该有两份没跑成的检查，实际 %v", broken)
		}
		for i := range 3 { // 比点了名的那一份新，又谁也没提：只按新旧留，收掉的就是点了名的
			out := l.taskDir() + "/rounds/" + strconv.Itoa(90+i) + "/check-0000000" + strconv.Itoa(i) + "/out"
			l.ok(os.MkdirAll(out, 0o700))
			l.write(out+"/command.out", "后来的")
		}
		l.killBoth()
		l.must("find")
		l.until("还停着", func(s status) bool { return slices.Contains(s.Held, "jobs") })
		for _, p := range append(named, path.FindAllString(l.r5Says(), -1)...) {
			if _, err := os.Stat(p); err != nil {
				l.Errorf("现状里叫人去看 %s，已经没有了：%v", p, err)
			}
		}
		l.do("resume")
		l.untilWait("deliver")
		kept := slices.DeleteFunc(broken, func(p string) bool { _, err := os.Stat(p); return err != nil })
		if len(kept) > 1 { // 没人再提了，照常只留最近的
			l.Errorf("配的是留一份，早先没跑成的两份检查还都在：%v", kept)
		}
		l.merge(expect{})
	})
}
