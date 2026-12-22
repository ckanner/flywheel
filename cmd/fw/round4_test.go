package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 第四轮清单第四节的例子，每个一个测试，在第三轮交回的程序上因为该有的原因不过。
// 复现大多来自两家评审（rework-4/），时序都由测试自己摆好，不靠睡。

// 3b：第二声先到，客户端改了代码、没交回执、写了结束，停下的钩子迟到；第一声随后到。
// 这时信还是 received，裁判跳过“先看现在的代码”，从对话记录把上一轮结掉、信回到 new，再拿旧版本验信。
// 规则：新一轮的钩子还活着、同一代里有没结的信，就先把上一轮补完，再按现在的代码验，不管信当时是什么状态。
func TestLateStopReceivedLetterUsesCurrentCode(t *testing.T) {
	for _, changed := range []bool{true, false} {
		j := newJudge(t)
		task.Must(exec.Command("git", "init", "-q", task.Config.Tree).Run())
		path := task.Config.Tree + "/code"
		task.Put(path, []byte("before"), 0600)
		before := j.snapshot()
		d := facts{Code: before.Code, Table: before.Table}
		j.record("restart", facts{})
		j.record("step", d)
		id, first := j.Gate.Letter.ID, hook.Note(j.Gate.Letter)
		d.Lost = true
		j.record("step", d)
		second := hook.Note(j.Gate.Letter)
		me := proc.Self()
		me = s10Seat(j, me)
		fire := func(op, turn, note string) {
			task.Save(task.Dir+"in/hook.json", task.Message{Op: op, Launch: 1, SeatGen: s10Gen, PID: me.PID, HookPID: me.PID, HookBorn: me.Born, Turn: turn, Prompt: note})
			j.input(task.Files("in"))
		}
		j.Transcript = task.Dir + "chat"
		start := func(turn, note string) string {
			return string(task.JSON(map[string]string{"type": "start", "turn": turn, "prompt": note})) + "\n"
		}
		task.Put(j.Transcript, []byte(start("second", second)), 0600)
		fire("start", "second", second)
		if changed {
			task.Put(path, []byte("after"), 0600)
		}
		if first == second || j.Gate.Letter.ID != id || j.Gate.Letter.State != "received" {
			t.Fatalf("没摆成要验的样子：%+v", j.Gate.Letter)
		}
		// 第二轮写了结束，停下的钩子还没到；第一声敲门的那一轮这时开始
		task.Put(j.Transcript, []byte(start("second", second)+`{"type":"end","turn":"second","how":"done"}`+"\n"+start("first", first)), 0600)
		fire("start", "first", first)
		b, err := os.ReadFile(task.Config.Tree + "/.fw/inbox/" + task.Num(id) + ".md")
		task.Must(err)
		if valid := strings.Contains(string(b), "状态：有效"); valid == changed {
			t.Errorf("代码改过没有：%v；信进门时是 received，裁判没按现在的代码验就把它当成：有效=%v（信 %s，会话 %s）", changed, valid, j.Gate.Letter.State, j.Session)
		}
	}
}

// 1h：检查和评审用了同一个编号，检查的正文盖掉评审的原话，换会话以后信里评审那段没了。
// 规则：存东西按来源加编号，不同来源不共用一个键。
func TestSameIDCheckDoesNotEraseReview(t *testing.T) {
	j := newJudge(t)
	j.record("restart", facts{})
	step := func(code string, receipt int) string { return j.record("step", facts{Code: code, Receipt: receipt}) }
	step("A", 0)
	step("B", j.Gate.Letter.ID)
	j.record("check.result", facts{Result: &result{Fails: []issue{}}})
	j.record("review.result", facts{Result: &result{Open: []issue{{ID: "p", Text: "评审原文"}}}})
	step("B", 0)
	step("B", 0)
	for _, code := range []string{"C", "D"} { // 两轮检查都在 p 上报同一个错，于是换会话，没关的全交给新会话
		step(code, j.Gate.Letter.ID)
		j.record("check.result", facts{Result: &result{Fails: []issue{{ID: "p", Text: "检查原文"}}}})
		step(code, 0)
		step(code, 0)
	}
	mail := j.Mail[j.Gate.Letter.ID]
	if !strings.Contains(mail, "评审原文") || !strings.Contains(mail, "检查原文") {
		t.Fatalf("评审和检查都用编号 p，正文存在同一个键下，检查的盖掉了评审的；换会话以后的信：\n%s", mail)
	}
}

// 3a：交付页先取版本、再列格、然后放行。列格期间代码被改了、又没有新的对话，就用旧的检查结论放行了新代码。
// 规则：放行之前的最后一步重新取它依据的代码版本；中间隔了慢动作（列格）就必须重取。
func TestMergeRechecksCodeAfterListingPanes(t *testing.T) {
	j, a, _, _ := mergeWhileListing(t, true)
	if now := j.snapshot().Code; j.Gate.Done && now != a.Code {
		t.Fatalf("验过的是 %s，按合并时列格期间代码已经变成 %s，还是记成已交付", a.Code, now)
	}
}

// 上一个的正对照：列格时代码没动，合并要收下。不然合并因为别的原因被拒，上一个也照样过。（第五轮评审 C-F04）
func TestMergeAcceptedWhenListingLeavesCodeAlone(t *testing.T) {
	j, a, why, replied := mergeWhileListing(t, false)
	b, err := os.ReadFile(task.Config.Tree + "/code")
	if err != nil || string(b) != "A" {
		t.Fatalf("没摆成要验的样子：代码该还是 A，读到 %q（%v）", b, err)
	}
	if !replied || why != "" || !j.Gate.Done {
		t.Fatalf("验过的是 %s，列格时代码没动，合并该收下：答复了 %v、答复 %q，已交付 %v", a.Code, replied, why, j.Gate.Done)
	}
}

// mergeWhileListing 摆出 A 的交付页，按合并；模拟的 Rex 在列格时（edit 为真）顺手把代码改成 B。返回验过的版本、合并的答复和答复了没有。
func mergeWhileListing(t *testing.T, edit bool) (j *runner, a task.Snapshot, why string, replied bool) {
	t.Helper()
	j = newJudge(t)
	task.Must(exec.Command("git", "init", "-q", task.Config.Tree).Run())
	path := task.Config.Tree + "/code"
	task.Put(path, []byte("A"), 0600)
	// 模拟的 Rex：列格时顺手把代码改成 B（使用者在编辑器里改的，没有新的对话）
	t.Setenv("FW_HOST", "sim")
	t.Setenv("FW_REX", task.Home+"/simulator")
	t.Setenv("REX_SERVER", "fake-only")
	t.Setenv("REVIEW_PATH", path)
	script := "#!/bin/sh\n"
	if edit {
		script += "printf B > \"$REVIEW_PATH\"\n"
	}
	task.Put(os.Getenv("FW_REX"), []byte(script+"echo '{\"blocks\":[{\"block_id\":\"w\"},{\"block_id\":\"d\"}]}'\n"), 0700)
	j.h = host.Load(true)
	j.h.Session = "s"
	j.h.Blocks["dev"] = "d"
	j.h.Blocks["run"] = "w"
	a = j.snapshot()
	j.record("restart", facts{})
	j.record("step", facts{Code: a.Code})
	j.record("step", facts{Code: a.Code, Receipt: j.Gate.Letter.ID})
	j.record("check.result", facts{Result: &result{Fails: []issue{}}})
	j.record("review.result", facts{Result: &result{Open: []issue{}}})
	j.record("step", facts{Code: a.Code})
	if j.Gate.Wait == nil || j.Gate.Wait.Kind != "deliver" {
		t.Fatalf("没摆出交付页：%+v", j.Gate.Wait)
	}
	task.Save(task.Dir+"in/merge.json", task.Message{Op: "merge", Args: []string{task.Num(j.Gate.Wait.ID)}})
	j.input(task.Files("in"))
	replied = task.Read(task.Dir+"out/merge.json", &why)
	return j, a, why, replied
}

// 4b：信箱的归属文件读不出，停止照样说成功，之后信箱谁也领不了（“归属不明”）。
// 规则：读不出不等于没有；答复就是结果，没放掉信箱就不能说好了。
func TestStopWithUnreadableMailboxOwnerSaysSo(t *testing.T) {
	j := newJudge(t)
	j.h = &host.Host{Mode: "none"}
	j.bindMailbox()
	j.record("restart", facts{})
	path := task.Config.Tree + "/.fw/mailbox.json"
	task.Put(path, []byte("{"), 0600)
	task.Save(task.Dir+"in/request.json", task.Message{Op: "stop"})
	j.input(task.Files("in"))
	var why string
	if !task.Read(task.Dir+"out/request.json", &why) {
		t.Fatal("停止没有答复")
	}
	if left := mailbox(false, soon()); why == "" && left != "" {
		t.Fatalf("信箱的归属文件读不出，停止却答复成功；之后再领信箱：%s", left)
	}
}

// 4a（裁判这一层）：停止时清理没收完（检查的登记身份不全，收不了），答复照样是成功的空串，信箱也还占着。
// 规则：说“好了”就是真好了：停止 = 进程都收了、信箱放了；没做到就说哪一步没做到。
func TestStopWithCleanupLeftSaysSo(t *testing.T) {
	j := newJudge(t)
	j.h = &host.Host{Mode: "none"}
	j.bindMailbox()
	j.record("restart", facts{})
	task.Save(task.Dir+"jobs/unknown.json", proc.Record{})
	task.Save(task.Dir+"in/request.json", task.Message{Op: "stop"})
	j.input(task.Files("in"))
	var why, owner string
	if !task.Read(task.Dir+"out/request.json", &why) || !j.Cleanup || !task.Read(task.Config.Tree+"/.fw/mailbox.json", &owner) || owner == "" {
		t.Fatalf("没摆成要验的样子：答复 %q，清理没完 %v，信箱归属 %q", why, j.Cleanup, owner)
	}
	if why == "" {
		t.Fatalf("清理没收完（%s），信箱还归这件事，停止却答复成功（空串）", j.Problem)
	}
}

// 1c：已经早退两次，第三次启动记下了、开出来了，客户端一起来就崩，裁判还没结算这次早退就被杀。
// 重放时要从记下的 launch 认出第三次，算三次早退、停下来找你，不开第四次。
// 名字里的“没记下”（开了还没记）由先记后开排除，那一半见 TestLaunchRecordedBeforeSeatStarts（第五轮评审 G-F25）。
// 规则：起之前先落盘一个独一的号，断在中间也认得出开过。
func TestUnrecordedThirdStartStillCounts(t *testing.T) {
	j := newJudge(t)
	t.Setenv("FW_HOST", "none")
	self := task.Self
	t.Cleanup(func() { task.Self = self })
	task.Self = "/usr/bin/true" // 开格只起这个，什么也不做
	task.Config.Dev = task.Client{Door: "codex", Command: []string{"/usr/bin/true"}}
	task.Config.Segments = 1
	task.Save(task.Dir+"spec.json", task.Config)
	j.h = host.Load(true)
	j.record("restart", facts{})
	me := proc.Self()
	dead := func(n int64) proc.Record { return proc.Record{PID: me.PID, Born: me.Born - n} } // 号对得上、出生时间对不上：已经没了
	for i := 1; i <= 3; i++ {                                                                // 三次：先记下开了，客户端登记了自己、一起来就崩
		gen := task.Generation(task.Num(i))
		j.h.Panes["dev"] = host.Pane{Gen: gen, Phase: "local", Launch: 1}
		j.h.Save()
		j.record("launch", facts{ID: "dev", Gen: gen})
		r := dead(int64(i))
		r.SeatGen = gen
		task.Save(hook.Path("dev", 1), proc.Client{Record: r, Launch: 1})
		if i < 3 {
			j.record("early.exit", facts{ID: "dev", Gen: gen})
		}
	}
	// 第三次：开出来了、客户端也崩了，裁判还没结算这次早退就被杀。重放一遍，像重启以后那样接着看
	for range 2 { // 重放两回，也只算一次
		j = replay(true)
		j.h = host.Load(false)
		before := len(task.Events(false))
		j.clients(map[string]bool{})
		log := string(task.Events(false)[before:])
		if seat := j.Seats["dev"]; seat == nil || seat.Early != 3 || !slices.Contains(j.Held, "startup") || strings.Contains(log, `"kind":"launch"`) {
			t.Fatalf("第三次启动开出来了、人已经没了，还没结算就断了；重放后该算三次早退、停下来找你，实际 %+v，停着 %v：\n%s", seat, j.Held, log)
		}
	}
}

// same 是同一个进程：号和出生时间都对得上（登记里多出来的座位代号、格号不算）。
func same(a, b proc.Record) bool { return a.PID == b.PID && a.Born == b.Born }

// 1b：先开的那个座位在拿锁之前慢了，后开的已经接了信、办到一半崩了；先开的那个这时才醒，盖掉登记。
// 它手里没信，旧的那一轮一直是在忙、已收到。
// 规则：每次开座位先落一个独一的号；拿到锁以后复核仍是当前这一次，不是就退。一代结束时名下没结的那一轮当场结掉。
func TestLateSeatDoesNotAdoptOldTurn(t *testing.T) {
	j := newJudge(t)
	t.Setenv("FW_HOST", "none")
	t.Setenv("REX_SERVER", "")
	t.Setenv("REX_BLOCK", "")
	fw := filepath.Join(t.TempDir(), "fw")
	if out, err := exec.Command("go", "build", "-tags", "fwtest", "-o", fw, ".").CombinedOutput(); err != nil {
		t.Fatalf("编不出 fw：%v\n%s", err, out)
	}
	// 第一次起的座位卡在拿锁之前，等测试放行；之后起的照常
	self := task.Self
	t.Cleanup(func() { task.Self = self })
	task.Self = task.Home + "/delay"
	t.Setenv("MY_BIN", fw)
	task.Put(task.Self, []byte(`#!/bin/sh
echo $$ >> "$FW_HOME/seats"
if mkdir "$FW_HOME/firstattempt" 2>/dev/null; then
    echo $$ > "$FW_HOME/firstpid"
    for i in $(seq 1 1500); do
        if test -f "$FW_HOME/permit"; then exec "$MY_BIN" "$@"; fi
        sleep 0.02
    done
    exit 1
fi
exec "$MY_BIN" "$@"
`), 0700)
	task.Must(exec.Command("git", "init", "-q", task.Config.Tree).Run())
	exe := task.Home + "/client"
	task.Put(exe, []byte("#!/bin/sh\necho \"$*\" >> \"$FW_HOME/starts\"\nexec sleep 1\n"), 0700)
	task.Config.Dev = task.Client{Door: "codex", Command: []string{exe}}
	task.Config.Segments = 1
	task.Config.MS.Seat = 1000 // 一秒没登记就再开一个：要验的正是先开的那个后来才醒
	t.Cleanup(func() { task.Config.MS.Seat = 0 })
	task.Save(task.Dir+"spec.json", task.Config)
	j.h = host.Load(true)
	j.bindMailbox()
	j.record("restart", facts{})
	j.tick() // 起第一个座位：它卡在拿锁之前
	starts := func(n int) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			if b, _ := os.ReadFile(task.Home + "/starts"); strings.Count(string(b), "\n") >= n {
				return
			}
		}
		t.Fatalf("等不到第 %d 个客户端起来", n)
	}
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) { // 过了重开的间隔，裁判起第二个
		if _, err := os.Stat(task.Home + "/starts"); err == nil {
			break
		}
		if time.Now().After(end) {
			t.Fatal("第二个座位没起来")
		}
		j.tick()
	}
	starts(1)
	r := j.seat("dev", 1)
	if !r.Alive() {
		t.Fatal("第二个客户端没登记")
	}
	// 第二个接了信、开始一轮，办到一半崩了
	j.record("hook.start", facts{Code: j.view.Code, Message: &task.Message{Op: "start", Turn: "busy1", SeatGen: proc.ClientAt("dev", 1).SeatGen, PID: r.PID, Launch: 1, Prompt: hook.Note(j.Gate.Letter)}})
	for r.Alive() {
		time.Sleep(10 * time.Millisecond)
	}
	proc.MustLock(task.Dir+"dev.group.lock", soon()).Close()
	b, _ := os.ReadFile(task.Home + "/firstpid")
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	first := proc.Lookup(pid) // 放行之前就认好：放行以后它可能很快认出自己过时、自己退了，那正是对的
	if !first.Alive() {
		t.Fatal("没摆成要验的样子：先开的那个座位不在了")
	}
	task.Put(task.Home+"/permit", nil, 0600) // 第一个这时才醒，拿到锁，登记自己
	// 它要么认出自己是旧一代、自己退了，要么（毛病还在）登记上去、起了客户端
	for end := time.Now().Add(10 * time.Second); first.Alive() && !same(proc.ClientAt("dev", 1).Record, first); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("先开的那个座位一直没动静")
		}
	}
	late := same(proc.ClientAt("dev", 1).Record, first) // 看登记本身，不经裁判按代过滤；当场就看：过一会儿它退了、换了人，就看不出来了
	for end := time.Now().Add(5 * time.Second); j.Turn == "busy1" && time.Now().Before(end); time.Sleep(40 * time.Millisecond) {
		j.tick()
	}
	turn, state := j.Turn, j.Gate.Letter.State
	j.record("ctl.pause", facts{ID: "收场", Message: &task.Message{Op: "pause"}})
	// 最后那几眼可能刚又开了一个座位，还没登记：开过几个，就等几个都报过到、都走了，再收临时目录。
	opened := strings.Count(string(task.Events(false)), `"kind":"launch"`)
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		b, _ := os.ReadFile(task.Home + "/seats")
		pids := strings.Fields(string(b))
		if len(pids) >= opened && !slices.ContainsFunc(pids, func(s string) bool {
			pid, _ := strconv.Atoi(s)
			r := proc.Lookup(pid)
			return r.Alive()
		}) {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("收场：开过 %d 个座位，报到的 %v，还没走完", opened, pids)
		}
	}
	proc.MustLock(task.Dir+"dev.group.lock", soon()).Close()
	if late || turn == "busy1" {
		t.Fatalf("迟到的座位盖掉了登记=%v；崩掉的那个客户端开的一轮（%s）还没结：会话 %s，信 %s", late, turn, j.Session, state)
	}
}

// 4f 的后一半：停止时给所有清理设的期限只属于那一次停止。以前它是包里的一个变量，停完不清：
// 期限一过，同一个进程里以后的“等锁”都悄悄变成只试一次，等不到就算了。
// 这里停完以后在同一个进程里再等一把锁：锁 100 毫秒后才放，给 1 秒期限，要等到、拿到。
func TestStopDeadlineClearedAfterStop(t *testing.T) {
	j := newJudge(t)
	j.h = &host.Host{Mode: "none"}
	j.bindMailbox()
	j.record("restart", facts{})
	task.Save(task.Dir+"in/request.json", task.Message{Op: "stop"})
	j.input(task.Files("in"))
	var why string
	if !task.Read(task.Dir+"out/request.json", &why) || why != "" {
		t.Fatalf("没摆成要验的样子：停止该顺利答复，答复是 %q", why)
	}
	path := task.Dir + "later.lock"
	held := proc.MustLock(path, time.Time{})
	if f, err := proc.Lock(path, time.Time{}); err == nil {
		f.Close()
		t.Fatal("没摆成要验的样子：锁还拿着，只试一次却拿到了")
	}
	go func() { time.Sleep(100 * time.Millisecond); held.Close() }()
	start := time.Now()
	f, err := proc.Lock(path, time.Now().Add(time.Second))
	if err != nil {
		t.Fatalf("停完以后再等一把锁（给了 1 秒，100 毫秒就放），却在 %v 后放弃了：%v。停止时的期限漏到了以后的等待里", time.Since(start), err)
	}
	f.Close()
}
