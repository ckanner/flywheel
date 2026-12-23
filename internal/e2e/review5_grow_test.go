package e2e

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"testing"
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
