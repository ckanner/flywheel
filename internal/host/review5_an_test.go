package host

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/task"
)

// AN04 回执没了（或者是空的），起动记录又只有半份：认不出这一格是不是这一代，不起。话里说的办法要真走得通：
// 光叫人按 find，find 读的是同一份坏文件，按多少次都一样。照话把那份文件挪走，再按 find，就开得出新的一格。
func TestBrokenStartRecordSaysAWayOut(t *testing.T) {
	const half = `{"pid":7`
	for what, receipt := range map[string][]byte{"回执没了": nil, "回执是空的": {}} {
		t.Run(what, func(t *testing.T) {
			h := closable(t)
			gen := task.Generation("1798004384692580000-6cd3770e117029ff")
			h.Blocks["run"] = "wheel"
			h.Panes = map[string]Pane{"run": {Gen: gen, Phase: "ready", Block: "wheel"}}
			h.Save()
			if receipt != nil {
				task.Put(gen.Receipt(), receipt, 0o600)
			}
			broken := gen.Starting()
			task.Put(broken, []byte(half), 0o600)
			gone := exec.Command("true") // 格子里的程序不起，退了：开格的那行 sh 记下过它的进程号
			task.Must(gone.Run())
			task.Put(gen.ExecPID(), []byte(strconv.Itoa(gone.Process.Pid)+"\n"), 0o600)
			t.Setenv("REX_BLOCK", "wheel")
			task.Config.MS.Run = 300
			said := func(err error) bool {
				if err == nil {
					return false
				}
				move, find := strings.Index(err.Error(), "挪"), strings.Index(err.Error(), "fw ctl find")
				return strings.Contains(err.Error(), broken) && move >= 0 && find > move
			}
			why := task.Try(func() { h.CheckBlock(gen) })
			if why == nil {
				t.Fatal("认不出是不是这一代，照样起了")
			}
			if !said(why) {
				t.Errorf("该先说把 %s 挪走，再按 find：%v", broken, why)
			}
			// find 自己碰上同一份坏文件，说的也是这条路，不是光报一句读不了
			if again := task.Try(func() { Load().Wake(true) }); !said(again) {
				t.Errorf("按 find，没说把哪份文件挪走：%v", again)
			}
			if b, _ := os.ReadFile(broken); string(b) != half {
				t.Errorf("读不明的那份动过了：%q", b)
			}
			task.Must(os.Rename(broken, task.Home+"/挪走的"))
			err := task.Try(func() { Load().Wake(true) }) // 模拟的 Rex 不会真起飞轮，等不到报到是应该的
			if did := s4Actions(); !strings.Contains(did, "new") && !strings.Contains(did, "split") {
				t.Errorf("照话做了再按 find，还是没开格：%v，动作：%s", err, did)
			}
		})
	}
}
