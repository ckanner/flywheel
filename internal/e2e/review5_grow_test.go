package e2e

import (
	"encoding/json"
	"fmt"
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

// r5Sizes 现状里每一项写了多少字节。gate 单说：它是裁判规则自己的状态，约定要整份写；里面 Rework 每返工一回多一条
// （每一条都要在眼前这一页重新点头才合并得了，不是历史）。each 是这样一条最多占多少：编号、段、约定、代码号、用例表。
func r5Sizes(l *lab) (sizes map[string]int, each int) {
	l.Helper()
	var all map[string]json.RawMessage
	l.ok(json.Unmarshal([]byte(read(l.taskDir()+"/state.json")), &all))
	var gate struct{ Rework map[string]json.RawMessage }
	l.ok(json.Unmarshal(all["gate"], &gate))
	for id, v := range gate.Rework {
		each = max(each, len(id)+len(`"":,`)+len(v))
	}
	sizes = map[string]int{}
	for key, v := range all {
		sizes[key] = len(v)
	}
	return sizes, each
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
		var sizes []map[string]int
		var each int
		seen := map[int]bool{} // rounds/ 底下前后有过哪些
		look := func() {
			dirs, err := os.ReadDir(l.taskDir() + "/rounds")
			l.ok(err)
			for _, d := range dirs {
				n, err := strconv.Atoi(d.Name())
				l.ok(err)
				seen[n] = true
			}
		}
		done := 0
		for _, upto := range []int{6, 10} {
			for ; done < upto; done++ {
				page := l.untilWait("deliver")
				look()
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
			var size map[string]int
			size, each = r5Sizes(l)
			counts, sizes = append(counts, last), append(sizes, size)
		}
		// 收是交付页出来以后某一眼的事，正好数在收之前会多一份：等它收，等不到才算在长
		var grew []string
		for end := time.Now().Add(15 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			grew, counts[1] = nil, r5Kinds(l.taskDir())
			for _, kind := range slices.Sorted(maps.Keys(counts[1])) {
				if was, now := counts[0][kind], counts[1][kind]; now > was {
					grew = append(grew, kind+" "+strconv.Itoa(was)+"→"+strconv.Itoa(now))
				}
			}
			if len(grew) == 0 || time.Now().After(end) {
				break
			}
		}
		if len(grew) > 0 {
			l.Errorf("又来了 4 轮，这几类还在一直多：%s", strings.Join(grew, "；"))
		}
		var was, now int
		var longer []string
		for _, key := range slices.Sorted(maps.Keys(sizes[1])) {
			if key == "gate" {
				continue
			}
			was, now = was+sizes[0][key], now+sizes[1][key]
			if sizes[1][key] > sizes[0][key]+20 { // 编号多一位、话长几个字不算
				longer = append(longer, fmt.Sprintf("%s %d→%d", key, sizes[0][key], sizes[1][key]))
			}
		}
		l.Logf("现状不算 gate：%d→%d 字节", was, now)
		if now > was+was/20 {
			l.Errorf("又来了 4 轮，现状（不算 gate）从 %d 字节长到 %d 字节：历史该在流水里，不该在现状里：%s", was, now, strings.Join(longer, "；"))
		}
		// gate 每多一轮，最多多一条返工、外加编号各长一位：没有别的该跟着轮数长
		if was, now := sizes[0]["gate"], sizes[1]["gate"]; now > was+4*(each+20) {
			l.Errorf("又来了 4 轮，gate 从 %d 字节长到 %d 字节：每轮只该多一条返工，一条 %d 字节", was, now, each)
		} else {
			l.Logf("gate：%d→%d 字节，一条返工 %d 字节", was, now, each)
		}
		var ever, left []int // 留的该是最近的三份，外加眼前这一页的；正在收的可以再多一份
		look()
		for n := range seen {
			ever = append(ever, n)
			if _, err := os.Stat(l.taskDir() + "/rounds/" + strconv.Itoa(n)); err == nil {
				left = append(left, n)
			}
		}
		slices.Sort(ever)
		slices.Sort(left)
		if n := len(left); n < 3+1 || n > 3+2 || !slices.Equal(left, ever[len(ever)-n:]) {
			l.Errorf("配的是留三份，加上眼前这一页，rounds/ 里该是最近的四份，实际 %v，前后有过 %v", left, ever)
		}
		l.merge(expect{})
	})
}

// 停掉以后没有下一眼了，最后一次就得收干净：检查的副本、排队敲门的目录、问在不在的条子、临时文件，一样不剩。
func TestStopLeavesNoScraps(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.oneReturn()
		l.book("turn", rule{"when": "start 1", "code": "甲"}, rule{"when": "fix 意见1", "code": "乙"}, rule{"when": "rework", "code": "丙"})
		l.open()
		page := l.untilWait("deliver")
		note := l.taskDir() + "/笔记.tmp" // 认不出是谁写的
		l.write(note, "别删")
		tmp := func() []string { all, _ := filepath.Glob(l.taskDir() + "/*.tmp"); return all }
		l.arm("judge", "rename", 1) // 临时文件写好了，改名之前被杀
		l.ctl("rework", strconv.Itoa(page), "再改一点")
		l.poll("杀到裁判", l.killed)
		l.wasKilled()
		l.untilWait("deliver")
		l.ok(os.Remove(l.home + "/killed"))
		l.armAfter("ctl", "rename", 1) // 条子递出去了，自己没来得及收就被杀
		for range 20 {
			if l.ctl("find"); l.killed() {
				break
			}
		}
		l.wasKilled()
		probes, _ := filepath.Glob(l.taskDir() + "/in/probe/*")
		half := append(tmp(), probes...)
		if len(half) < 2 { // 笔记之外至少还有一样
			l.Logf("被杀的人留下的，停之前就已经收掉了：%v", half)
		}
		l.must("stop")
		l.poll("都退了", l.noRun)
		scraps := regexp.MustCompile(`(^|/)tree/$|^in/probe/.|^out/probe/.|\.tmp$|\.wake$|^wait/.`)
		var left []string
		for kind, n := range r5Kinds(l.taskDir()) {
			if scraps.MatchString(kind) && kind != "笔记.tmp" {
				left = append(left, kind+" "+strconv.Itoa(n))
			}
		}
		// 守护说过话的留着，一句没说的一份不留
		guards := l.r5Glob("*-guard-*.out")
		for _, p := range guards {
			if i, err := os.Stat(l.taskDir() + "/" + p); err == nil && i.Size() == 0 {
				left = append(left, "空的 "+p)
			}
		}
		// 敲成了的一份不留；没敲成的留着，流水里记过几回没敲成，最多就几份（多半一回也没有）
		missed := strings.Count(read(l.taskDir()+"/events.jsonl"), `"kind":"missing"`)
		if queued := l.r5Glob("queue/*"); len(queued) > missed {
			left = append(left, fmt.Sprintf("没敲成 %d 回，排队的却剩 %d 份 %v", missed, len(queued), queued))
		}
		slices.Sort(left)
		if len(left) > 0 {
			l.Errorf("停干净了，还剩这些没人收：%s", strings.Join(left, "；"))
		}
		if read(note) != "别删" {
			l.Error("笔记.tmp 认不出是谁写的，不该删")
		}
		l.settled()
	})
}

// 放开过的信箱也留最近 keep 份，先后看最后一次改名的时间：名字、内容改过的时间在这里都是反着的。
// 更旧的，登记的那一件确认已经不在干活才收：目录没了的、停妥了的；说不清的、还在干活的一份不动，超过了就说有几份、在哪儿。
func TestReleasedMailboxesAreKeptByCount(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		work, homes := l.tree+"/.fw/", l.dir+"/别处/tasks/"
		l.spec["keep"] = 2
		l.oneReturn()
		mine := l.task
		l.task = "T0" // 先有一件，干完停了，放开过一份：它确实不在干活了
		l.open()
		l.untilWait("deliver")
		l.must("stop")
		l.poll("都退了", l.noRun)
		stopped := r5Released(l)
		if len(stopped) != 1 {
			l.fail("没摆成：停掉一件该放开一份信箱，实际 %v", stopped)
		}
		l.task = mine
		l.open()
		l.untilWait("deliver")
		alive := homes + "看不清"
		put := func(path, text string) {
			l.ok(os.MkdirAll(filepath.Dir(path), 0o700))
			l.write(path, text)
		}
		put(alive+"/state.json", `{"gate":{"Launch":1}}`)
		age := time.Now().Add(-time.Hour)
		plant := func(name, box string) string { // 按放开的先后摆，一份比一份晚；里面的时间一份比一份早
			put(work+"摆着/inbox/1.md", name)
			if box != "" {
				put(work+"摆着/mailbox.json", strconv.Quote(box)) // 登记是一个 JSON 字符串：“编号 任务目录”
				l.ok(os.Chtimes(work+"摆着/mailbox.json", age, age))
			}
			l.ok(os.Chtimes(work+"摆着", age, age))
			age = age.Add(-time.Hour)
			l.ok(os.Rename(work+"摆着", work+"released-"+name))
			time.Sleep(20 * time.Millisecond)
			return work + "released-" + name
		}
		put(homes+"清空了/别的.txt", "")
		l.ok(os.Remove(homes + "清空了/别的.txt"))
		other := "1009-00000000000000a9" // 原来的地方已经是另一件
		put(homes+"换号了/mailbox.json", strconv.Quote(other))
		put(homes+"换号了/host.json", `{"Task":"换号了","Instance":"`+other+`"}`)
		old := []string{stopped[0], plant("98-empty", "1006-00000000000000a6 "+homes+"清空了"), plant("97-other", "1007-00000000000000a7 "+homes+"换号了"), plant("9-gone", "1000-00000000000000a0 "+homes+"没了甲"), plant("8-gone", "1001-00000000000000a1 "+homes+"没了乙")}
		unsure := []string{plant("7-half", "ccccc"), plant("6-hidden", "1002-00000000000000a2 "+alive), plant("5-none", "")}
		var own string
		l.ok(json.Unmarshal([]byte(read(l.mail()+"mailbox.json")), &own))
		busy := plant("4-busy", own) // 登记的就是正在干活的这一件
		l.ok(os.Chmod(alive, 0))     // 还在不在干活，看不见
		l.Cleanup(func() { os.Chmod(alive, 0o700) })
		young := []string{plant("3-gone", "1003-00000000000000a3 "+homes+"没了丙"), plant("2-gone", "1004-00000000000000a4 "+homes+"没了丁")}
		theirs := map[string]string{work + "使用者自己的.txt": "别动", work + "released.txt": "也别动", l.tree + "/released-x/mailbox.json": `"1000-00000000000000a0 ` + homes + `没了甲"`}
		for path, text := range theirs {
			put(path, text)
		}
		there := func(path string) bool { _, err := os.Lstat(path); return err == nil }
		check := func(when string, gone, kept []string) {
			l.Helper()
			for end := time.Now().Add(8 * time.Second); slices.ContainsFunc(gone, there) && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			}
			for _, dir := range gone {
				if there(dir) {
					l.Errorf("%s：%s 比最近两份旧，那一件也确实不在干活了，还没收", when, filepath.Base(dir))
				}
			}
			for _, dir := range kept {
				if !there(dir + "/inbox/1.md") {
					l.Errorf("%s：%s 不该动", when, filepath.Base(dir))
				}
			}
			for path, text := range theirs {
				if read(path) != text {
					l.Errorf("%s：动了 %s", when, path)
				}
			}
		}
		_, before := l.runs()
		l.killJudge() // 裁判起来以后收
		l.poll("新的裁判起来了", func() bool { _, now := l.runs(); return now != 0 && now != before })
		l.untilWait("deliver")
		check("干活的时候", old, slices.Concat(unsure, []string{busy}, young))
		// 说盘上一共几份，还是说确认不了的有几份（正在干活的那一份算不算在里面），都行
		if says := l.r5Says(); !strings.Contains(says, work) || !regexp.MustCompile(`[346] ?份`).MatchString(says) {
			l.Errorf("超过两份、又不敢收，该说有几份（一共 6 份；确认不了的 3 份，连正在干活的 4 份）、在 %s：%s", work, says)
		}
		if s := l.state(); len(s.Held) != 0 || s.wait() != "deliver" {
			l.Errorf("收不掉旧信箱不该停下来等人：%v %s", s.Held, s.wait())
		}
		link, far := work+"released-1-link", l.dir+"/别人的目录"
		put(far+"/mailbox.json", strconv.Quote("1005-00000000000000a5 "+homes+"没了戊"))
		put(far+"/inbox/1.md", "1-link")
		l.ok(os.Symlink(far, link))
		l.must("stop")
		l.poll("都退了", l.noRun)
		check("停了以后", append(old, young[0]), append(unsure, young[1], link))
		all := slices.DeleteFunc(r5Released(l), func(p string) bool { return p == link || p == busy || slices.Contains(unsure, p) })
		if len(all) != 2 {
			l.Errorf("停了以后，说得清的该剩最近的两份（自己刚放开的算一份），实际 %v", all)
		}
	})
}

// 现状或者提示里点了名的文件，不许被 keep 收掉：叫人去看，人去了却没有。
// 真会点到旧页的是评审、检查自己写的说明：指着它在 FW_OUT 里留的一份。意见开着，后面几页检查先没过，评审一直没再跑，
// 点名的还是当初那一页。飞轮自己说的话只点最近那一次的输出，收下新结果就换掉了，摆不出这个场面。
func TestNamedOutputIsNotCollected(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "code": "甲"}, rule{"when": "fix 意见1", "code": "乙"}, rule{"when": "fix 红1", "code": "丙"},
			rule{"when": "fix 红2", "code": "丁"}, rule{"when": "fix 红3", "code": "戊", "hold": "看着"},
			rule{"when": "rework", "times": 1, "code": "改1"}, rule{"when": "rework", "times": 1, "code": "改2"}, rule{"when": "rework", "times": 1, "code": "改3"})
		l.book("check", rule{"when": "乙|", "fails": []string{"红1"}}, rule{"when": "丙|", "fails": []string{"红2"}}, rule{"when": "丁|", "fails": []string{"红3"}})
		l.book("review", rule{"when": "甲|", "open": []string{"意见1"}, "texts": map[string]string{"意见1": "看 @OUT@/why.txt 第 3 行"}})
		script := `"$@" || exit; f=$FW_OUT/result.json; echo 详情 > "$FW_OUT/why.txt"; sed "s|@OUT@|$FW_OUT|" "$f" > "$f.2" && mv "$f.2" "$f"`
		l.spec["review"] = append([]string{"/bin/sh", "-c", script, "review"}, l.spec["review"].([]string)...)
		l.spec["keep"] = 1
		l.open()
		l.untilLog("第四页也没过，正在改", 1, holding("看着"))
		why := l.r5Glob("rounds/*/review-*/out/why.txt")
		named := func() string { // 现状里点名的那一份
			return regexp.MustCompile(regexp.QuoteMeta(l.taskDir()) + `/rounds/[^ "]*/why\.txt`).FindString(l.r5Says())
		}
		path := named()
		if path == "" {
			l.fail("没摆成：意见1 还开着，现状里该有它的说明，点着 why.txt：%s", l.r5Says())
		}
		failed := l.r5Glob("rounds/*/check-*")
		if len(why) > 1 || len(failed) < 1 {
			l.fail("没摆成：评审该只跑过一次，实际 %v %v", why, failed)
		}
		var old []string // 谁也没点名的旧页，这时候该收掉了：收的那一步确实走过
		for _, e := range l.log() {
			if e.Ev == "result" && e.Kind == "check" && e.Code == "乙" {
				old = append(old, strings.TrimPrefix(filepath.Dir(filepath.Dir(e.Out)), l.taskDir()+"/"))
			}
		}
		if len(old) != 1 {
			l.fail("没摆成：乙该正好查过一次，实际 %v", old)
		}
		l.r5Swept("配的是留一份，又来过两页，也没人点它的名", old...)
		if _, err := os.Stat(path); err != nil {
			l.Errorf("现状里叫人去看 %s，已经没有了：%v", path, err)
		}
		l.release("看着")
		l.r5Pages(3)
		if named() == "" { // 没人再提了，照新旧算
			l.r5Swept("没人再点它的名了，又来过三页", strings.TrimPrefix(filepath.Dir(filepath.Dir(filepath.Dir(path))), l.taskDir()+"/"))
		}
		l.merge(expect{})
	})
}

// 停的时候没放开、后来你按 release 放开的，也算放开：放开它的那条命令照样把旧的收掉，这时候没有裁判了。
func TestReleaseCommandSweepsOldMailboxes(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.oneReturn()
		l.spec["keep"] = 1
		l.open()
		l.untilWait("deliver")
		l.Cleanup(func() { os.Chmod(l.tree+"/.fw", 0o700) })
		l.ok(os.Chmod(l.tree+"/.fw", 0o500)) // 改不了名：放不开
		l.must("stop")
		l.poll("都退了", l.noRun)
		l.ok(os.Chmod(l.tree+"/.fw", 0o700))
		if now := r5Released(l); len(now) != 0 {
			l.fail("没摆成：停的时候该放不开，实际 %v", now)
		}
		var old []string   // 都退了才摆：能收它们的只有放开的那条命令
		for i := range 3 { // 登记的那件都没了，先后就是摆的先后
			l.ok(os.MkdirAll(l.tree+"/.fw/摆着", 0o700))
			l.write(l.tree+"/.fw/摆着/mailbox.json", strconv.Quote(r5Token(i)+" "+l.dir+"/别处/tasks/没了"))
			path := l.tree + "/.fw/released-" + r5Token(i)
			l.ok(os.Rename(l.tree+"/.fw/摆着", path))
			time.Sleep(20 * time.Millisecond) // 改名的时间分得出先后
			old = append(old, path)
		}
		l.must("release")
		if now := r5Released(l); len(now) != 1 || slices.Contains(old, now[0]) {
			l.Errorf("配的是留一份，命令退了就该只剩自己刚放开的那一份，实际 %v", now)
		}
		l.settled()
	})
}

// keep 写成负数，开任务时就拒，说得出是哪一项，什么也不留下。
func TestNegativeKeepIsRefused(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.oneReturn()
		l.spec["keep"] = -1
		l.writeSpec(l.dir + "/spec.json")
		if code, out := l.ctl("open", l.dir+"/spec.json"); code != 1 || !strings.Contains(out, "keep") {
			l.Errorf("keep 是负数，该退出 1、说是 keep：%d %s", code, out)
		}
		if _, err := os.Stat(l.taskDir()); err == nil {
			l.Error("没开成，任务目录却留下了")
		}
		l.ctl("stop")
	})
}
