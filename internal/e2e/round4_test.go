package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// 第三轮全量重跑查出来的两处，都是拿“锁有没有人占”当“有没有人在跑”：
//   - 探测抢锁：叫醒的那一段起了 fw run 以后，每隔一会儿自己把 run.lock 拿一下再放开，看它起没起来；
//     钩子也这样看。新起的 fw run 正好在那一下去拿锁，拿不到；不开 Rex 时它不重试，悄悄退了。
//   - find 空当：父的刚被强杀，它起的裁判还没退，锁还被拿着。这时叫 find，find 当成还在跑，
//     说好了；那个裁判转眼退了，谁也没在跑。
// 改完算数的标准：探测的人不能让真正要起来的那一位起不来；find 退出 0 的时候，确实有一个裁判在跑，
// 做不到就说清楚原因、退出非 0；开不开 Rex 都算。两处都碰运气才碰得上，这里把时机卡死。

// bothHosts 是不开 Rex，再加上外面指定的那一种（默认真 Rex）。
func bothHosts() []string {
	if h := host(); h != "none" {
		return []string{"none", h}
	}
	return []string{"none"}
}

// 探测拿着锁的那一下本来只有几微秒，新起的 fw run 去拿锁本来也很快，碰上要看运气。
// 就把程序里拿锁那一下换掉：FW_HOME/probe-slow 在的时候，
//   - 不是 fw run、不是裁判，只试一次去拿 run.lock 的（就是探测），拿到以后多拿 600 毫秒再放；
//   - fw run 去拿 run.lock 之前先慢 150 毫秒，保证它去拿的时候探测正拿着。
//
// 两边各记一笔：probe-held 是探测拿着过，run-missed 是 fw run 拿锁没拿到。
// 程序要是改成探测不拿锁了，这里就没有可以放慢的，测试自然过。
var probeSlow struct {
	sync.Once
	fw  string
	err error
}

func probeSlowFw(t *testing.T) string {
	t.Helper()
	probeSlow.Do(func() { probeSlow.fw, probeSlow.err = buildProbeSlow() })
	if probeSlow.err != nil {
		t.Fatal(probeSlow.err)
	}
	return probeSlow.fw
}

func buildProbeSlow() (string, error) {
	dir := filepath.Join(built.dir, "probe-slow")
	replace := map[string]string{}
	if path := os.Getenv("FW_OVERLAY"); path != "" { // 正在验改坏的那一版：在它的基础上换
		var over struct{ Replace map[string]string }
		if err := json.Unmarshal([]byte(read(path)), &over); err != nil {
			return "", err
		}
		replace = over.Replace
	}
	abs, _ := filepath.Abs("../proc/proc.go")
	text := read(abs)
	if over := replace[abs]; over != "" {
		text = read(over)
	}
	const head = "func Lock(path string, end time.Time) (*os.File, error) {"
	if strings.Count(text, head) != 1 {
		return "", fmt.Errorf("internal/proc/proc.go 里找不到 %q，放慢拿锁的改法对不上原文", head)
	}
	text = strings.Replace(text, head, "func lockReal(path string, end time.Time) (*os.File, error) {", 1)
	text += `
func Lock(path string, end time.Time) (*os.File, error) {
	if _, e := os.Stat(task.Home + "/probe-slow"); e != nil || !strings.HasSuffix(path, "/run.lock") {
		return lockReal(path, end)
	}
	if task.Role == "run" {
		time.Sleep(150 * time.Millisecond)
	}
	f, err := lockReal(path, end)
	switch {
	case task.Role == "run" && f == nil:
		probeNote("run-missed")
	case task.Role != "run" && task.Role != "judge" && end.IsZero() && f != nil:
		probeNote("probe-held")
		time.Sleep(600 * time.Millisecond)
	}
	return f, err
}

func probeNote(name string) {
	if f, e := os.OpenFile(task.Home+"/"+name, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600); e == nil {
		fmt.Fprintln(f, os.Getpid(), task.Role)
		f.Close()
	}
}
`
	for _, pkg := range []string{`"fmt"`, `"strings"`, `"time"`} {
		if !strings.Contains(text, pkg) {
			text = strings.Replace(text, "import (", "import (\n\t"+pkg, 1)
		}
	}
	out := dir + "-proc.go"
	if err := os.WriteFile(out, []byte(text), 0o600); err != nil {
		return "", err
	}
	replace[abs] = out
	b, _ := json.Marshal(map[string]any{"Replace": replace})
	if err := os.WriteFile(dir+".json", b, 0o600); err != nil {
		return "", err
	}
	fw := filepath.Join(built.dir, "fw-probe-slow")
	args := []string{"build"}
	if raceOn {
		args = append(args, "-race")
	}
	if out, err := exec.Command("go", append(args, "-overlay", dir+".json", "-tags", "fwtest", "-o", fw, "../../cmd/fw")...).CombinedOutput(); err != nil {
		return "", fmt.Errorf("%v\n%s", err, out)
	}
	return fw, nil
}

// quietThenKilled 开一件事，等开发办完第一封信、这一轮的停下的钩子也到了（之后不会再有钩子去叫醒裁判），
// 再把裁判父子一起强杀：飞轮突然没了，等着人去叫。
func (l *lab) quietThenKilled() {
	l.Helper()
	l.open()
	l.untilLog("开发办完第一封信", 1, ev("did"))
	l.poll("这一轮停下的钩子到了", func() bool {
		return strings.Contains(read(l.home+"/tasks/"+l.task+"/events.jsonl"), `"kind":"hook.stop"`)
	})
	l.poll("裁判父子都在", func() bool { p, j := l.runs(); return p != 0 && j != 0 })
	l.killBoth()
	l.poll("裁判父子都没了", l.noRun)
}

// runningAfterFind 核对 find 的结果：退出 0，那一刻就得有 fw run 在跑，裁判随后起来；退出非 0 要说清原因。
// strict 是不许退出非 0：没有什么挡着它起来，就得起来。
func (l *lab) runningAfterFind(code int, out string, strict bool, why string) {
	l.Helper()
	if code != 0 {
		if strict || strings.TrimSpace(out) == "" {
			l.fail("find 退出 %d（%s）：%s", code, strings.TrimSpace(out), why)
		}
		l.Logf("find 没起来，退出 %d，说了原因：%s", code, strings.TrimSpace(out))
		return
	}
	if parent, _ := l.runs(); parent == 0 {
		l.fail("find 退出 0，可这时没有 fw run 在跑：%s", why)
	}
	l.poll("find 以后裁判起来了", func() bool { _, j := l.runs(); return j != 0 })
}

// 探测抢锁：find 起了 fw run，接着拿锁探测它起没起来；fw run 去拿锁时正碰上探测拿着。
func TestProbeDoesNotStopTheStart(t *testing.T) {
	t.Parallel()
	for _, where := range bothHosts() {
		t.Run(where, func(t *testing.T) {
			t.Parallel()
			l := newLab(t, "codex", where)
			b, err := os.ReadFile(probeSlowFw(t))
			l.ok(err)
			l.ok(os.WriteFile(l.fw, b, 0o700))
			l.quietThenKilled()
			l.write(l.home+"/probe-slow", "")
			code, out := l.ctl("find")
			missed, held := read(l.home+"/run-missed"), read(l.home+"/probe-held")
			l.ok(os.Remove(l.home + "/probe-slow"))
			l.runningAfterFind(code, out, true, fmt.Sprintf(
				"新起的 fw run 去拿锁时，探测的那一下正拿着（探测拿着过 %d 次），它拿不到锁（%d 次）就退了",
				strings.Count(held, "\n"), strings.Count(missed, "\n")))
			l.settled()
		})
	}
}

// find 空当：父的刚死，它起的裁判还没退，锁还被拿着；半秒以后那个裁判退了。
// 测试自己替那个还没退的裁判拿着锁。
func TestFindWhileOldJudgeLeaving(t *testing.T) {
	t.Parallel()
	for _, where := range bothHosts() {
		t.Run(where, func(t *testing.T) {
			t.Parallel()
			l := newLab(t, "codex", where)
			l.quietThenKilled()
			f, err := os.OpenFile(l.home+"/tasks/"+l.task+"/run.lock", os.O_RDWR, 0)
			l.ok(err)
			l.ok(unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB))
			gone := make(chan struct{})
			time.AfterFunc(500*time.Millisecond, func() { f.Close(); close(gone) })
			code, out := l.ctl("find")
			<-gone
			l.runningAfterFind(code, out, false,
				"叫 find 的时候锁还被正要退的那个裁判拿着，find 当成还在跑；它退了以后谁也没在跑")
			l.settled()
		})
	}
}
