package gate

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// 小模型捣乱，Go 的裁判跟着走，逐步对照。串数：FW_LOCKSTEP，默认三千。
// FW_CHOICE=1 时只比“选了什么”，不比整个现状；改坏规则的那一轮用它，免得靠看内部状态来抓。

func keyText(k *Key) string {
	if k == nil {
		return "-"
	}
	return fmt.Sprintf("%d/%s/%s/%d", k.Segment, k.Code, k.Table, k.Contract)
}

func itemsText(items []Item) string {
	var b []string
	for _, i := range items {
		b = append(b, i.Kind+":"+i.ID)
	}
	return strings.Join(b, " ")
}

func set(s []string) string { return "{" + strings.Join(s, " ") + "}" }

func bit(b bool) int {
	if b {
		return 1
	}
	return 0
}

func choiceText(s *State) string {
	wait, letter, check := "-", "-", "-"
	if w := s.Wait; w != nil {
		arg := w.Arg
		if w.Kind == "deliver" {
			arg = keyText(w.Key)
		}
		wait = fmt.Sprintf("%s#%d %s", w.Kind, w.ID, arg)
	}
	if l := s.Letter; l != nil {
		letter = fmt.Sprintf("%d[%s]%s k%d", l.ID, itemsText(l.Items), l.State, l.Knock)
	}
	if c := s.Check; c != nil {
		check = fmt.Sprintf("%d@%s", c.N, keyText(&c.Key))
	}
	return fmt.Sprintf("wait=%s letter=%s check=%s launch=%d seg=%d done=%d", wait, letter, check, s.Launch, s.Segment, bit(s.Done))
}

func stateText(s *State) string {
	letter, last, checks := "-", "-", "nil"
	if l := s.Letter; l != nil {
		letter = fmt.Sprintf("%s l%d t%s %d %d", keyText(&l.Key), l.Launch, l.Turn, l.Tries, l.Lost)
	}
	if r := s.Last; r != nil {
		last = fmt.Sprintf("%s %s %s %s %d", keyText(&r.Key), r.Stage, set(r.Fails), set(r.Open), bit(r.Judged))
	}
	if s.Base.Checks != nil {
		checks = set(s.Base.Checks)
	}
	var rework []string
	for _, id := range slices.Sorted(maps.Keys(s.Rework)) {
		rework = append(rework, id+"="+keyText(s.Rework[id]))
	}
	return fmt.Sprintf("p%d q%d c%d todo=[%s] letter=%s last=%s open=%s fails=%s base=%s %s %s up=%d rework=%s ruled=%s n=%d",
		bit(s.Paused), bit(s.Quota), s.Contract, itemsText(s.Todo), letter, last, set(s.Open), set(s.Fails),
		checks, set(s.Base.Left), set(s.Base.Closed), bit(s.Upgraded), set(rework), set(s.Ruled), s.N)
}

type line struct {
	op     string
	args   []any
	ret    any
	choice string
	state  string
	seen   Seen
}

func parse(raw []byte) (line, error) {
	var f []json.RawMessage
	if err := json.Unmarshal(raw, &f); err != nil {
		return line{}, err
	}
	var l line
	json.Unmarshal(f[0], &l.op)
	if len(f) < 6 {
		for _, raw := range f[1:] {
			var n any
			if err := json.Unmarshal(raw, &n); err != nil {
				return l, err
			}
			l.args = append(l.args, n)
		}
		return l, nil
	}
	var s struct {
		Code, Table, Session string
		Question             int
		Dispute              []any
		Receipt, Lost        bool
	}
	for i, to := range []any{&l.args, &s, &l.ret, &l.choice, &l.state} {
		if err := json.Unmarshal(f[i+1], to); err != nil {
			return l, err
		}
	}
	l.seen = Seen{Code: s.Code, Table: s.Table, Session: s.Session, Lost: s.Lost}
	if s.Question != 0 {
		l.seen.Question = &Question{Contract: s.Question}
	}
	if s.Dispute != nil {
		l.seen.Dispute = &Dispute{Issue: s.Dispute[0].(string), Proof: s.Dispute[1].(string), Contract: int(s.Dispute[2].(float64))}
	}
	l.seen.Receipt = func(int) bool { return s.Receipt }
	return l, nil
}

func (l line) num(i int) int { return int(l.args[i].(float64)) }
func (l line) str(i int) string {
	if f, ok := l.args[i].(float64); ok {
		return strconv.Itoa(int(f))
	}
	return l.args[i].(string)
}
func (l line) yes(i int) bool { return l.args[i].(bool) }
func (l line) list(i int) []string {
	out := []string{}
	for _, v := range l.args[i].([]any) {
		out = append(out, v.(string))
	}
	return out
}

func apply(s *State, l line) any {
	w := l.seen
	switch l.op {
	case "step":
		if a := s.Step(w); a != "" {
			return a
		}
		return nil
	case "turn_started":
		s.TurnStarted(l.str(0), l.num(1), l.num(2))
	case "turn_stopped":
		s.TurnStopped(l.str(0), l.yes(1), w)
	case "check_done":
		s.CheckDone(l.num(0), l.str(1), l.list(2), l.list(3))
	case "appeal_reply":
		s.AppealReply(l.num(0), l.yes(1), w)
	case "quota_out":
		s.QuotaOut()
	case "quota_back":
		s.QuotaBack()
	case "pause":
		s.Pause()
	case "resume":
		s.Resume()
	case "answer":
		return s.Answer(l.num(0), l.str(1), w)
	case "contract_changed":
		s.ContractChanged(l.list(0), w)
	case "unstick":
		return s.Unstick(l.num(0), l.str(1), l.str(2), w)
	case "ack":
		return s.Ack(l.num(0), l.str(1), w)
	case "ask_rework":
		return s.AskRework(l.num(0), l.str(1), w)
	case "merge":
		return s.Merge(l.num(0), w)
	case "restart":
		s.Restart()
	default:
		panic("不认识的动作 " + l.op)
	}
	return nil
}

// replay 走完一份记录，返回真的走完了几串、多少步。每走几步就把现状存成 JSON 再读回来，存盘不能改变结论。
func replay(r io.Reader) (runs, steps int, err error) {
	in := bufio.NewScanner(r)
	in.Buffer(make([]byte, 1<<20), 1<<24)
	onlyChoice := os.Getenv("FW_CHOICE") != ""
	var s *State
	var trail []string
	seed, total := -1, -1
	for in.Scan() {
		l, err := parse(in.Bytes())
		if err != nil {
			return runs, steps, fmt.Errorf("记录读不懂：%w", err)
		}
		switch l.op {
		case "W":
			s, seed, trail = New(l.num(1)), l.num(0), nil
			continue
		case "E":
			if l.num(0) != seed {
				return runs, steps, fmt.Errorf("记录乱了：%d 和 %d", l.num(0), seed)
			}
			runs++
			continue
		case "T":
			total = l.num(0)
			continue
		}
		got := apply(s, l)
		steps++
		if trail = append(trail, fmt.Sprintf("%s%v → %v", l.op, l.args, l.ret)); len(trail) > 12 {
			trail = trail[1:]
		}
		if got != l.ret || choiceText(s) != l.choice || !onlyChoice && stateText(s) != l.state {
			return runs, steps, fmt.Errorf("种子 %d，走到：\n  %s\n小模型：%v\n  %s\n  %s\nGo：%v\n  %s\n  %s",
				seed, strings.Join(trail, "\n  "), l.ret, l.choice, l.state, got, choiceText(s), stateText(s))
		}
		if steps%7 == 0 && !onlyChoice {
			b, err := json.Marshal(s)
			if err != nil {
				return runs, steps, err
			}
			s = new(State)
			if err := json.Unmarshal(b, s); err != nil {
				return runs, steps, err
			}
		}
	}
	if err := in.Err(); err != nil {
		return runs, steps, err
	}
	if total != runs {
		return runs, steps, fmt.Errorf("没写完就断了：说好 %d 串，走完 %d 串", total, runs)
	}
	return runs, steps, nil
}

func TestLockstep(t *testing.T) {
	want := 3000
	if v := os.Getenv("FW_LOCKSTEP"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			t.Fatal(err)
		}
		want = n
	}
	const size = 1000
	type part struct{ first, n, segments int }
	jobs := make(chan part)
	var mu sync.Mutex
	var wg sync.WaitGroup
	var runs, steps int
	for range max(1, runtime.NumCPU()-2) {
		wg.Go(func() {
			for p := range jobs {
				if t.Failed() {
					continue
				}
				c := exec.Command("python3", "-B", "testdata/lockstep.py", strconv.Itoa(p.first), strconv.Itoa(p.n), strconv.Itoa(p.segments))
				c.Stderr = os.Stderr
				out, err := c.StdoutPipe()
				if err == nil {
					err = c.Start()
				}
				if err != nil {
					t.Error(err)
					continue
				}
				n, st, err := replay(out)
				if err != nil {
					c.Process.Kill()
					t.Error(err)
				}
				if e := c.Wait(); e != nil && err == nil {
					t.Error("小模型没跑完：", e)
				}
				mu.Lock()
				runs, steps = runs+n, steps+st
				mu.Unlock()
			}
		})
	}
	// 先照小模型原样分两段走满 want 串，再走五分之一不分段的
	total := 0
	for _, seg := range []struct{ segments, n int }{{2, want}, {0, want / 5}} {
		for first := 0; first < seg.n; first += size {
			jobs <- part{first, min(size, seg.n-first), seg.segments}
		}
		if seg.n > 0 {
			total += seg.n + 4 // 外加四串剧本
		}
	}
	close(jobs)
	wg.Wait()
	if !t.Failed() && runs != total {
		t.Errorf("要走 %d 串，真的走完 %d 串", total, runs)
	}
	t.Logf("走完 %d 串（分两段 %d，不分段 %d，剧本各四串），%d 步", runs, want, want/5, steps)
}
