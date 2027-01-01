package host

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/task"
)

// 中途评审 M01：开格、关格会改东西，发出去了就不能杀。等不及就不等，这一眼记成“结果未知”，
// 下一眼去核对回执。杀掉它，回执永远写不出来，格子却可能已经开了：继续以后会再开一格。
func TestInterruptedOpenIsNotRepeated(t *testing.T) {
	for _, how := range []string{"按暂停", "到期"} {
		t.Run(how, func(t *testing.T) {
			h := s4Rex(t, `if test -e finished; then echo '{"blocks":[{"block_id":"wheel"},{"block_id":"new"}]}'; else echo '{"blocks":[{"block_id":"wheel"}]}'; fi`)
			sim := task.Home + "/simulator"
			b, _ := os.ReadFile(sim)
			task.Put(sim, []byte(strings.Replace(string(b), `>> actions;`, `>> actions; sleep 1.5; touch finished;`, 1)), 0o700)
			delete(h.Blocks, "dev")
			h.Save()
			role, rex := task.Role, task.Config.MS.Rex
			defer func() { task.Role, task.Config.MS.Rex = role, rex }()
			task.Role = "judge"
			task.Mk(task.Dir + "in")
			pause := task.Dir + "in/p.json"
			if how == "到期" {
				task.Config.MS.Rex = 500
			}
			go func() {
				for end := time.Now().Add(5 * time.Second); how == "按暂停" && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
					if s4Actions() != "" {
						task.Save(pause, task.Message{Op: "pause"})
						return
					}
				}
			}()
			var start time.Time
			var failed, err error
			for range 20 { // 机器忙的时候，开格前那几条查询也可能过了期限；没发出开格的不算
				start = time.Now()
				if err = task.Try(func() { failed = h.Open("dev", 1) }); s4Actions() != "" {
					break
				}
			}
			if took := time.Since(start); took > 1400*time.Millisecond || err == nil && failed == nil {
				t.Errorf("开格还没做完：%s 才回来，说的是 %v %v", took, err, failed)
			}
			os.Remove(pause)
			task.Config.MS.Rex = 8000
			for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
				if _, err := os.Stat(task.Home + "/finished"); err == nil {
					break
				}
			}
			time.Sleep(200 * time.Millisecond)
			if _, err := os.Stat(task.Home + "/finished"); err != nil {
				t.Error("开格的命令被杀了，做到一半")
			}
			// 继续以后再来：认得出上一次已经开好了
			var again *Host
			err = task.Try(func() { again = Load(); failed = again.Open("dev", 1) })
			if n := strings.Count(s4Actions(), "\n"); n != 1 {
				t.Errorf("上一次开格的结果还没核对，又开了一格：一共 %d 次", n)
			}
			if err != nil || failed != nil || Load().Blocks["dev"] != "new" {
				t.Errorf("没认回上一次开的那一格：%v %v %v", err, failed, Load().Blocks)
			}
		})
	}
}

// 关格也一样：发出去了就让它做完。
func TestInterruptedCloseIsNotKilled(t *testing.T) {
	h := s4Rex(t, `echo '{"blocks":[{"block_id":"wheel"},{"block_id":"editor"}]}'`)
	sim := task.Home + "/simulator"
	b, _ := os.ReadFile(sim)
	task.Put(sim, []byte(strings.Replace(string(b), `>> actions;`, `>> actions; sleep 1; touch finished;`, 1)), 0o700)
	h.Panes["dev"] = Pane{Gen: "d1", Phase: "ready", Block: "editor", Launch: 1} // 飞轮自己开的，才许关
	h.Save()
	role := task.Role
	defer func() { task.Role = role }()
	task.Role = "judge"
	task.Mk(task.Dir + "in")
	go func() {
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			if s4Actions() != "" {
				task.Save(task.Dir+"in/p.json", task.Message{Op: "pause"})
				return
			}
		}
	}()
	task.Try(func() { h.Close("dev") })
	time.Sleep(1500 * time.Millisecond)
	if _, err := os.Stat(task.Home + "/finished"); err != nil {
		t.Error("关格的命令被暂停杀了，关没关不知道")
	}
}
