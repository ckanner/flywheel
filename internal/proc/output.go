package proc

import (
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/ckanner/flywheel/internal/task"
	"golang.org/x/sys/unix"
)

const WriteFailPrefix = "写不进去"

// LastLine 返回日志末尾最后一行非空输出，去掉 recover 打出的 "panic: " 前缀。
func LastLine(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	if info, err := f.Stat(); err == nil && info.Size() > 64<<10 {
		_, _ = f.Seek(info.Size()-(64<<10), io.SeekStart)
	}
	b, err := io.ReadAll(io.LimitReader(f, 64<<10))
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if s := strings.TrimSpace(lines[i]); s != "" {
			return strings.TrimPrefix(s, "panic: ")
		}
	}
	return ""
}

const logLimit = 1 << 20

// 启动者随时可能退出，崩溃报告必须直写文件。持有 wake.lock 时才轮换，
// 不给叫醒者设进程级的文件大小限制，以免传给它启动的裁判。
func WakeLog() (*os.File, error) {
	path := task.Dir + "wake.out"
	task.Point("output")
	if info, err := task.Stat(path); err == nil && info.Size() >= logLimit {
		if err := task.Rotate(path); err != nil {
			return nil, err
		}
	} else if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	return task.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
}

func logOutput(cmd *exec.Cmd, path string) *os.File {
	task.Point("output")
	flags := os.O_CREATE | os.O_EXCL | os.O_WRONLY
	if strings.Contains(path, "-guard-") {
		flags |= unix.O_EXLOCK
	}
	f, err := task.OpenFile(path, flags, 0600)
	task.Must(err)
	cmd.Stdout, cmd.Stderr = f, f
	return f
}

// 崩溃和竞态报告直接写文件描述符。只限制飞轮自己，不能限制检查命令写文件。
func limitOutput() unix.Rlimit {
	var old unix.Rlimit
	task.Must(unix.Getrlimit(unix.RLIMIT_FSIZE, &old))
	limit := old
	limit.Cur = min(old.Cur, logLimit)
	task.Must(unix.Setrlimit(unix.RLIMIT_FSIZE, &limit))
	return old
}

func startChild(cmd *exec.Cmd, old unix.Rlimit) error {
	task.Must(unix.Setrlimit(unix.RLIMIT_FSIZE, &old))
	defer limitOutput()
	return cmd.Start()
}

// 只保留最后一段。读满一圈后从头覆盖，清组后再按时间顺序一次落盘。
func capture(reader *os.File, path string) func() {
	const marker = "[输出已截断，仅保留末尾]\n"
	done := make(chan []byte, 1)
	go func() {
		defer reader.Close()
		buf := make([]byte, logLimit)
		total := int64(0)
		for {
			n, err := io.ReadFull(reader, buf)
			total += int64(n)
			if err == nil {
				continue
			}
			if total > logLimit {
				buf = append(buf[n:], buf[:n]...)
				copy(buf, marker)
			} else {
				buf = buf[:total]
			}
			done <- buf
			return
		}
	}()
	return func() {
		reader.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
		task.Put(path, <-done, 0600)
	}
}

// 每个终端只有一个写者。终端停读时只留最新一屏，裁判和父进程都不用等它。
func Display(w io.Writer) func(string) {
	pages := make(chan string, 1)
	go func() {
		for page := range pages {
			io.WriteString(w, page)
		}
	}()
	return func(page string) {
		select {
		case <-pages:
		default:
		}
		pages <- page
	}
}
