package host

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// AJ05 认格子：先看这一次开格的回执；回执认不出，看这一代头一回起来时自己记下的格号；两样都没有，照旧起。
func TestCheckBlock(t *testing.T) {
	const good = `{"block_ids":["wheel"]}`
	for name, c := range map[string]struct {
		receipt string // "没有"就是没有这个文件
		first   string // 这一代头一回起来时记下的格号，空的是没起来过；“坏：”后面是文件里写的字，“不让读”是系统说读不了
		block   string // 现在站在哪一格
		want    string // 空的是照起
	}{
		"回执对得上":             {good, "", "wheel", ""},
		"回执对不上":             {good, "", "mine", "过期"},
		"环境里没有格号":           {good, "wheel", "", "过期"},
		"回执对得上，不看头一回":       {good, "mine", "wheel", ""},
		"没有回执，没起来过":         {"没有", "", "wheel", ""},
		"没有回执，头一回就是这一格":     {"没有", "wheel", "wheel", ""},
		"没有回执，头一回是另一格":      {"没有", "wheel", "mine", "过期"},
		"回执是空的，没起来过":        {"", "", "wheel", ""},
		"回执是空的，头一回就是这一格":    {"", "wheel", "wheel", ""},
		"回执是空的，头一回是另一格":     {"", "wheel", "mine", "过期"},
		"回执只有半份，没起来过":       {good[:12], "", "wheel", ""},
		"回执只有半份，头一回就是这一格":   {good[:12], "wheel", "wheel", ""},
		"回执只有半份，头一回是另一格":    {good[:12], "wheel", "mine", "过期"},
		"回执没了，头一回起来的记录没有格号": {"没有", "没记", "wheel", ""},
		// AL06 只有文件不存在才算没有。读出来是坏的、系统说读不了，都不起，说清是哪个文件
		"没有回执，头一回的记录是空的":   {"没有", "坏：", "wheel", "starting.json"},
		"没有回执，头一回的记录只有半份":  {"没有", `坏：{"pid":7`, "wheel", "starting.json"},
		"没有回执，头一回的记录不让读":   {"没有", "不让读", "wheel", "starting.json"},
		"回执是空的，头一回的记录只有半份": {"", `坏：{"pid":7`, "wheel", "starting.json"},
		"回执对得上，头一回的记录坏了不碍": {good, `坏：{"pid":7`, "wheel", ""},
	} {
		t.Run(name, func(t *testing.T) {
			h, gen := closable(t), task.Generation("1798004384692580000-6cd3770e117029ff")
			task.Must(os.MkdirAll(filepath.Dir(gen.Receipt()), 0o700))
			if c.receipt != "没有" {
				task.Put(gen.Receipt(), []byte(c.receipt), 0o600)
			}
			if text, ok := strings.CutPrefix(c.first, "坏："); ok {
				task.Put(gen.Starting(), []byte(text), 0o600)
			} else if c.first == "不让读" {
				task.Put(gen.Starting(), []byte("{}"), 0)
			} else if c.first != "" {
				task.Save(gen.Starting(), proc.Record{PID: 999999, Born: 1, Block: strings.TrimPrefix(c.first, "没记")})
			}
			t.Setenv("REX_BLOCK", c.block)
			err := task.Try(func() { h.CheckBlock(gen) })
			if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
				t.Errorf("该是 %q，得到 %v", c.want, err)
			}
			if _, err := os.Stat(gen.Receipt()); (err != nil) != (c.receipt == "没有") {
				t.Errorf("认一眼格子，把回执弄没了或者建出来了：%v", err)
			}
		})
	}
}

// 回执锁着，就是开格的还没办完：等它落定再认；等到了先看停妥没有；一直不落定，说清等的是哪一份。
func TestCheckBlockWaitsForTheReceipt(t *testing.T) {
	for name, c := range map[string]struct {
		write, block string
		stop, never  bool
		want         string
	}{
		"落定了，对得上":  {`{"block_ids":["wheel"]}`, "wheel", false, false, ""},
		"落定了，对不上":  {`{"block_ids":["wheel"]}`, "mine", false, false, "过期"},
		"等着的时候停妥了": {`{"block_ids":["wheel"]}`, "wheel", true, false, proc.Stopped},
		"一直不落定":    {"", "wheel", false, true, "receipt.json"},
	} {
		t.Run(name, func(t *testing.T) {
			h, gen := closable(t), task.Generation("1798004384692580000-6cd3770e117029ff")
			ms := task.Config.MS.Rex
			t.Cleanup(func() { task.Config.MS.Rex = ms })
			if task.Config.MS.Rex = 20000; c.never {
				task.Config.MS.Rex = 300
			}
			task.Must(os.MkdirAll(filepath.Dir(gen.Receipt()), 0o700))
			lock, err := proc.Lock(gen.Receipt(), time.Now().Add(time.Second))
			task.Must(err)
			defer lock.Close()
			t.Setenv("REX_BLOCK", c.block)
			done := make(chan error, 1)
			go func() { done <- task.Try(func() { h.CheckBlock(gen) }) }()
			if !c.never {
				select {
				case err := <-done:
					t.Fatalf("回执还锁着，就有了结论：%v", err)
				case <-time.After(200 * time.Millisecond):
				}
				task.Must(os.WriteFile(gen.Receipt(), []byte(c.write), 0o600))
				if c.stop {
					task.Put(task.Dir+"state.json", []byte(`{"gate":{"Launch":1},"StopComplete":true}`), 0o600)
				}
				lock.Close()
			}
			select {
			case err = <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("五秒还没结论")
			}
			if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
				t.Errorf("该是 %q，得到 %v", c.want, err)
			}
		})
	}
}

// AJ06 开的时候写的是相对路径：转成绝对的再记，以后在哪儿叫 rex 都是同一个。机器名、别的写法原样留着。
func TestRelativeServerIsRecordedInFull(t *testing.T) {
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	t.Chdir(dir)
	t.Setenv("FW_HOME", t.TempDir())
	t.Setenv("FW_HOST", "rex")
	task.Init("ctl", "T1")
	for in, want := range map[string]string{
		"./my.sock":        dir + "/my.sock",
		"a b/my.sock":      dir + "/a b/my.sock",
		"../x/my.sock":     filepath.Dir(dir) + "/x/my.sock",
		"/a/s.sock":        "/a/s.sock",
		"unix:///a/s.sock": "/a/s.sock",
		"work":             "work",
		"host:8080":        "host:8080",
		"tcp://h:1":        "tcp://h:1",
	} {
		t.Setenv("REX_SERVER", in)
		if got := FromEnv().Server; got != want {
			t.Errorf("写的是 %q，记的是 %q，该是 %q", in, got, want)
		}
	}
}

// AL10 unix:// 后面跟相对路径的，不知道是哪儿的，开的时候就拒绝，不记下来等以后认不出。
func TestRelativeUnixAddressIsRefused(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	t.Setenv("FW_HOST", "rex")
	task.Init("ctl", "T1")
	for _, in := range []string{"unix://my.sock", "unix://./my.sock", "unix://a/my.sock", "unix://"} {
		t.Setenv("REX_SERVER", in)
		if err := task.Try(func() { t.Errorf("写的是 %q，记成了 %q", in, FromEnv().Server) }); err == nil || !strings.Contains(err.Error(), "unix:// 后面要写全路径") {
			t.Errorf("写的是 %q，该拒绝并说清怎么写，得到 %v", in, err)
		}
	}
}
