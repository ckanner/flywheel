package proc

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/task"
)

// 收组的那几句放在哪个文件、哪个包，测试不管，只有这一行要认：查会话号的那个变量。挪了就改这一行。
var sidOf = &task.Getsid

// swapKill 做一份编译时的替换：给整组发信号那一句，在 proc、task 两个包里找，换成 body 里的 swapped。
func swapKill(t *testing.T, body string) (overlay string) {
	t.Helper()
	const old = "unix.Kill(-r.PID, unix.SIGKILL)"
	var over struct{ Replace map[string]string }
	if path := os.Getenv("FW_OVERLAY"); path != "" { // 正在验改坏的那一版：在它的基础上换
		b, err := os.ReadFile(path)
		task.Must(err)
		task.Must(json.Unmarshal(b, &over))
	}
	if over.Replace == nil {
		over.Replace = map[string]string{}
	}
	dir, found := t.TempDir(), 0
	for _, pkg := range []string{"../proc", "../task"} {
		files, err := filepath.Glob(pkg + "/*.go")
		task.Must(err)
		for _, file := range files {
			if strings.HasSuffix(file, "_test.go") {
				continue
			}
			path, err := filepath.Abs(file)
			task.Must(err)
			from := path
			if over.Replace[path] != "" {
				from = over.Replace[path]
			}
			b, err := os.ReadFile(from)
			task.Must(err)
			if n := strings.Count(string(b), old); n == 0 {
				continue
			} else {
				found += n
			}
			over.Replace[path] = dir + "/" + filepath.Base(path)
			task.Must(os.WriteFile(over.Replace[path], []byte(strings.Replace(string(b), old, "swapped(-r.PID)", 1)), 0o600))
			extra := filepath.Join(filepath.Dir(path), "zz_swapped.go")
			over.Replace[extra] = dir + "/zz_swapped.go"
			task.Must(os.WriteFile(over.Replace[extra], []byte("package "+filepath.Base(filepath.Dir(path))+"\n"+body), 0o600))
		}
	}
	if found != 1 {
		t.Fatalf("没摆成（不算程序不对）：%q 在 proc、task 里该恰好一处，找到 %d 处", old, found)
	}
	overlay = dir + "/overlay.json"
	task.Must(os.WriteFile(overlay, task.JSON(over), 0o600))
	return overlay
}
