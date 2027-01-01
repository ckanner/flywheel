package hook

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 钩子当场看到的四样：哪种开场、对话记录那时多长、自己哪一刻出生、哪一次开机。裁判按它们排先后、分历史。

func stampClock() int64 {
	var ts unix.Timespec
	task.Must(unix.ClockGettime(unix.CLOCK_MONOTONIC, &ts))
	return ts.Nano()
}

// stampHook 跑一次钩子，返回它投下的那一条，和“它已经起来了、正在读输入”的那一刻。
func stampHook(t *testing.T, kind string, in map[string]any) (map[string]any, int64) {
	t.Helper()
	s9Home(t, `echo '{"blocks":[]}'`)
	r := proc.Self()
	r.SeatGen = "dev1"
	task.Save(Path("dev", 1), proc.Client{Record: r, Launch: 1})
	for k, v := range map[string]string{"FW_PID": task.Num(r.PID), "FW_SEAT_GEN": "dev1", "FW_LAUNCH": "1", "FW_SEAT": "dev"} {
		t.Setenv(k, v)
	}
	read, write, err := os.Pipe()
	task.Must(err)
	defer read.Close()
	stdin := os.Stdin
	os.Stdin = read
	defer func() { os.Stdin = stdin }()
	done := make(chan error, 1)
	go func() { done <- task.Try(func() { Hook(kind) }) }()
	// 管子只装得下 64 KiB：写得完这一大段空白，就是它已经在读了
	_, err = write.Write(bytes.Repeat([]byte(" "), 1<<20))
	task.Must(err)
	reading := stampClock()
	_, err = write.Write(task.JSON(in))
	task.Must(err)
	task.Must(write.Close())
	if err := <-done; err != nil {
		t.Fatalf("钩子没走完：%v", err)
	}
	mail, err := os.ReadDir(task.Dir + "in")
	task.Must(err)
	if len(mail) != 1 {
		t.Fatalf("收件夹里有 %d 条，该正好一条", len(mail))
	}
	b, err := os.ReadFile(task.Dir + "in/" + mail[0].Name())
	task.Must(err)
	all := map[string]any{}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	task.Must(d.Decode(&all))
	return all, reading
}

func TestHookSaysWhatItSaw(t *testing.T) {
	boot, err := unix.Sysctl("kern.bootsessionuuid")
	task.Must(err)
	dir := t.TempDir()
	task.Must(os.WriteFile(dir+"/chat", []byte("0123456789"), 0o600))
	for _, c := range []struct {
		name, kind string
		in         map[string]any
		source     any
		size       any
	}{
		{"开场", "session", map[string]any{"source": "clear", "transcript_path": dir + "/chat"}, "clear", json.Number("10")},
		{"记录还没有", "session", map[string]any{"source": "startup", "transcript_path": dir + "/none"}, "startup", json.Number("0")},
		{"开始", "start", map[string]any{"prompt_id": "p1", "prompt": "", "transcript_path": dir + "/chat"}, nil, json.Number("10")},
		{"停下", "stop", map[string]any{"prompt_id": "p1", "transcript_path": dir + "/chat"}, nil, json.Number("10")},
		{"没说记录在哪儿", "start", map[string]any{"prompt_id": "p1", "prompt": ""}, nil, nil},
		{"多长取不到", "stop", map[string]any{"prompt_id": "p1", "transcript_path": dir + "/chat/under"}, nil, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			c.in["session_id"] = "s1"
			before := stampClock()
			got, reading := stampHook(t, c.kind, c.in)
			if src := got["source"]; src != c.source && !(c.source == nil && src == "") {
				t.Errorf("source 是 %v，该是 %v", src, c.source)
			}
			if size := got["ChatSize"]; size != c.size {
				t.Errorf("ChatSize 是 %v，该是 %v（nil 是没写）", size, c.size)
			}
			if got["Boot"] != boot {
				t.Errorf("Boot 是 %v，该是 %v", got["Boot"], boot)
			}
			n, _ := got["Born"].(json.Number)
			if born, err := n.Int64(); err != nil || born < before || born > reading {
				t.Errorf("Born 是 %v，该在 %d 和 %d 之间：一起来就读，不等输入", got["Born"], before, reading)
			}
		})
	}
}
