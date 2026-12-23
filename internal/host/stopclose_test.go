package host

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 停妥以后关格：关得掉的都关，关不掉、来不及、连不上的逐个报出格号，一格没关成不耽误别的格；期限到了就回话，发出去的关格命令让它自己做完。
func TestCloseStoppedSaysWhichPanesAreLeft(t *testing.T) {
	const both = `if test -e gone-wheel; then a=; else a='{"block_id":"wheel"}'; fi; if test -e gone-editor; then b=; else b='{"block_id":"editor"}'; fi
	if test -n "$a" && test -n "$b"; then c=,; else c=; fi; echo "{\"blocks\":[$a$c$b]}"`
	for name, c := range map[string]struct {
		blocks, close string
		wait          time.Duration
		left, gone    []string
	}{
		"都关得掉":    {both, `touch "gone-$4"`, 5 * time.Second, nil, []string{"wheel", "editor"}},
		"开发那格关不掉": {both, `test "$4" = editor && { echo 关不掉 >&2; exit 1; }; touch "gone-$4"`, 5 * time.Second, []string{"editor"}, []string{"wheel"}},
		"连不上":     {`echo "no Rex server is running" >&2; exit 4`, `touch "gone-$4"`, 5 * time.Second, []string{"wheel", "editor"}, nil},
		"一格要关三秒":  {both, `sleep 3; touch "gone-$4"`, 1500 * time.Millisecond, []string{"wheel", "editor"}, []string{"editor"}},
		"期限已经用完":  {both, `touch "gone-$4"`, 0, []string{"wheel", "editor"}, nil},
		"格子早就不在了": {`echo '{"blocks":[]}'`, `touch "gone-$4"`, 5 * time.Second, nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			h := s4Rex(t, c.blocks)
			sim := task.Home + "/simulator"
			b, err := os.ReadFile(sim)
			task.Must(err)
			task.Put(sim, []byte(strings.Replace(string(b), "  *) echo", `  "block close") echo "$2 $3" >> actions; `+c.close+" ;;\n  *) echo", 1)), 0o700)
			h.Panes = map[string]Pane{"run": {Gen: "r1", Phase: "ready", Block: "wheel"}, "dev": {Gen: "d1", Phase: "ready", Block: "editor"}}
			h.Save()
			for role, block := range map[string]string{"run": "wheel", "dev": "editor"} {
				task.Put(h.Panes[role].Receipt(), []byte(`{"block_ids":["`+block+`"]}`), 0o600)
			}
			task.Save(h.Panes["run"].Starting(), proc.Record{PID: 999999, Born: 1}) // 起它的那一个早就退了
			start := time.Now()
			said := CloseStopped(start.Add(c.wait))
			if took := time.Since(start); took > c.wait+time.Second {
				t.Errorf("期限 %s，用了 %s 才回话", c.wait, took)
			}
			for _, block := range []string{"wheel", "editor"} {
				want := false
				for _, l := range c.left {
					want = want || l == block
				}
				if strings.Contains(said, block) != want {
					t.Errorf("%s 该不该报：%v。说的是 %q", block, want, said)
				}
			}
			if len(c.left) == 0 && said != "" {
				t.Errorf("都关干净了还说：%q", said)
			}
			for end := time.Now().Add(5 * time.Second); len(c.gone) > 0 && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
				if _, err := os.Stat(task.Home + "/gone-" + c.gone[len(c.gone)-1]); err == nil {
					break
				}
			}
			for _, block := range c.gone {
				if _, err := os.Stat(task.Home + "/gone-" + block); err != nil {
					t.Errorf("%s 没关掉，或者关到一半被杀了。说的是 %q，做过的：%q", block, said, s4Actions())
				}
			}
			if c.wait == 0 && s4Actions() != "" {
				t.Errorf("期限用完了还去关：%q", s4Actions())
			}
		})
	}
}
