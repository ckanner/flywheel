package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/task"
)

// 放进收件夹的每一条，都像真的那样写着自己哪一刻出生、哪一次开机；钩子还写着那时对话记录有多长。

var (
	stampLast  int64
	stampZero  int64 // 重启过电脑：钟从这一刻重新走
	stampBoots int   // 重启过几回
)

// stampNow 是钩子和 fw ctl 一起来就读的那个钟，一回比一回大。
func stampNow() int64 {
	var ts unix.Timespec
	task.Must(unix.ClockGettime(unix.CLOCK_MONOTONIC, &ts))
	stampLast = max(stampLast+1, ts.Nano()-stampZero)
	return stampLast
}

func stampBoot() string {
	b, err := unix.Sysctl("kern.bootsessionuuid")
	task.Must(err)
	if stampBoots > 0 {
		b += "-" + task.Num(stampBoots)
	}
	return b
}

// stampReboot 是电脑重启了一回：钟从头走，换了一个开机编号。程序里读这个钟的那一处照着变（见 fuzzSeams）。
func stampReboot() {
	stampZero += stampNow()
	stampLast = 0
	stampBoots++
	task.Must(os.Setenv("FW_OUTER_ZERO", strconv.FormatInt(stampZero, 10)))
	task.Must(os.Setenv("FW_OUTER_BOOTS", "-"+task.Num(stampBoots)))
}

// saveIn 放一条进收件夹。自己写明了的不动；没写明哪一刻出生，就是现在。
func saveIn(path string, m any) {
	all := fields(m, map[string]any{"Born": stampNow(), "Boot": stampBoot()})
	if hook, _ := all["PID"].(json.Number); hook != "" && hook != "0" {
		if chat, _ := all["Path"].(string); chat != "" && all["ChatSize"] == nil {
			all["ChatSize"] = 0
			if i, err := os.Stat(chat); err == nil {
				all["ChatSize"] = i.Size()
			}
		}
	}
	task.Save(path, all)
}

// bornAt 写明一条是哪一刻出生的。
func bornAt(m task.Message, at int64) map[string]any {
	return fields(m, map[string]any{"Born": at})
}

// fields 把一条拆成一项一项，盖在 on 上面。数照原样留着：出生时刻有十九位，转成小数会丢掉末几位。
func fields(m any, on map[string]any) map[string]any {
	d := json.NewDecoder(bytes.NewReader(task.JSON(m)))
	d.UseNumber()
	task.Must(d.Decode(&on))
	return on
}

// 你按的键算在按下的那一刻：fw ctl 一起来就读钟，不是投信那一刻。命令卡在半路上（等锁、读一份大文件），早按的不能变成晚按的。
func TestAKeyIsBornWhenYouPressIt(t *testing.T) {
	if os.Getenv("_KEY_CTL") != "" { // 敲命令的那一头，另一个进程
		fmt.Println("起来了", stampNow())
		os.Args = []string{"fw", "ctl", "pause", "T1"}
		main()
		os.Exit(0)
	}
	newJudge(t)
	for _, path := range task.Files("in") {
		task.Must(os.Remove(path))
	}
	host.FromEnv().Register() // 命令要认得出这件事：编号、规格都备齐
	task.Save(task.Dir+"spec.json", task.Config)
	// 投信以前要读的一份，大到要读一阵
	task.Put(task.Dir+"failure.json", []byte(`{"Junk":[0`+strings.Repeat(",0", 7<<20)+`]}`), 0o600)
	c := exec.Command(os.Args[0], "-test.run=^TestAKeyIsBornWhenYouPressIt$")
	c.Env = append(os.Environ(), "_KEY_CTL=1")
	var said bytes.Buffer
	c.Stdout, c.Stderr = &said, &said
	before := stampClock()
	task.Must(c.Start())
	done := make(chan struct{})
	go func() { c.Wait(); close(done) }()
	defer func() { c.Process.Kill(); <-done }()
	for end := time.Now().Add(20 * time.Second); len(task.Files("in")) == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			c.Process.Kill()
			<-done
			t.Fatalf("二十秒没投出来：%s", said.String())
		}
	}
	sent := stampClock()
	all := map[string]any{}
	b, err := os.ReadFile(task.Files("in")[0])
	task.Must(err)
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	task.Must(d.Decode(&all))
	c.Process.Kill()
	<-done
	var began int64
	if _, err := fmt.Sscanf(said.String(), "起来了 %d", &began); err != nil {
		t.Fatalf("没起来：%s", said.String())
	}
	if sent-began < 40_000_000 {
		t.Fatalf("没拖住：起来到投信只有 %d 毫秒", (sent-began)/1_000_000)
	}
	if all["Op"] != "pause" || all["Boot"] != stampBoot() {
		t.Errorf("该写着按的是什么、哪一次开机：%s", b)
	}
	if born, _ := all["Born"].(json.Number); born == "" {
		t.Errorf("没写几时按的：%s", b)
	} else if at, err := born.Int64(); err != nil || at < before || at-began > (sent-began)/2 {
		t.Errorf("起来以后 %d 毫秒才投信，写的却是起来以后 %d 毫秒按的", (sent-began)/1_000_000, (at-began)/1_000_000)
	}
}

func stampClock() int64 {
	var ts unix.Timespec
	task.Must(unix.ClockGettime(unix.CLOCK_MONOTONIC, &ts))
	return ts.Nano()
}

// 出生时刻和开机编号全程序只有 Stamp 一处读：两处各读各的，早晚就比不成。proc.go 估开机时间另用同一个钟，不算。
func TestOnlyStampReadsTheClock(t *testing.T) {
	const home = "../../internal/task/task.go"
	for word, also := range map[string]string{"unix.CLOCK_MONOTONIC,": "../../internal/proc/proc.go", "kern.bootsessionuuid": ""} {
		found := map[string]int{}
		for _, dir := range []string{".", "../../internal"} {
			task.Must(filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
				if err == nil && strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go") && !strings.Contains(path, "/e2e/") {
					b, err := os.ReadFile(path)
					task.Must(err)
					if n := strings.Count(string(b), word); n > 0 && path != also {
						found[path] = n
					}
				}
				return err
			}))
		}
		if len(found) != 1 || found[home] != 1 {
			t.Errorf("%s 该只在 Stamp 里出现一次，实际 %v", word, found)
		}
	}
}
