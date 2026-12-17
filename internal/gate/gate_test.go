package gate

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestEmptyChecksSurviveJSON(t *testing.T) {
	s := New(1)
	w := Seen{Receipt: func(id int) bool { return id == 1 }}
	if s.Base.Checks != nil || s.Step(w) != "knock" || s.Step(w) != "check" {
		t.Fatalf("开工时状态异常 %+v", s)
	}
	s.CheckDone(3, "checks", nil, nil)
	if s.Step(w) != "return" {
		t.Fatal("第一次检查没有比较基准")
	}
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var restored State
	if err := json.Unmarshal(data, &restored); err != nil {
		t.Fatal(err)
	}
	w.Table = "v2"
	if restored.Base.Checks == nil || restored.Step(w) != "check" {
		t.Fatal("上次的空失败集丢失，或没有重新检查")
	}
	restored.CheckDone(4, "checks", []string{"b", "a", "b"}, nil)
	if restored.Step(w) != "upgrade" || !slices.Equal(restored.Fails, []string{"a", "b"}) {
		t.Fatalf("检查没有进展，应升档并保留失败集 %+v", restored)
	}
}

func TestRulingDuringTurn(t *testing.T) {
	s := New(1)
	s.Todo, s.Open = []Item{{"fix", "p"}}, []string{"p"}
	s.Step(Seen{})
	s.TurnStarted("t", 1, 2)
	s.TurnStopped("t", true, Seen{})
	w := Seen{Dispute: &Dispute{"p", "成立", 1}}
	if s.Step(w) != "appeal" {
		t.Fatal("没有发起申诉")
	}
	s.Restart()
	s.AppealReply(3, false, w)
	s.AppealReply(4, true, w)
	if !s.Unstick(5, "review", "", w) || s.Todo[0].Kind != "ruled" || s.Letter.Items[0].Kind != "fix" {
		t.Fatal("重启后应只认新申诉，裁定只更新待办")
	}
	if s.Step(Seen{Receipt: func(id int) bool { return id == 1 }}) != "check" || len(s.Todo) != 0 {
		t.Fatal("旧信的回执应按意见编号划掉待办")
	}
}

func TestReworkBoundToDelivery(t *testing.T) {
	s := New(1)
	w := Seen{Receipt: func(int) bool { return true }}
	for _, want := range []string{"knock", "check", "segment", "check", "deliver"} {
		if got := s.Step(w); got != want {
			t.Fatalf("得到 %q，预期 %q", got, want)
		}
		if want == "check" {
			s.CheckDone(s.Check.N, "pass", nil, nil)
		}
	}
	if s.Launch != 1 || !s.AskRework(5, "r", w) || s.Step(w) != "knock" || s.Step(w) != "deliver" {
		t.Fatal("整体检查应留在原会话，返工办完后应重新交付")
	}
	if s.Merge(8, w) || s.Ack(5, "r", w) || !s.Ack(8, "r", w) {
		t.Fatal("返工只能在当前页确认，确认前不能合并")
	}
	w.Code = "v2"
	if s.Merge(8, w) || s.Step(w) != "unpage" || s.Step(w) != "check" {
		t.Fatal("代码变化应撤页重查")
	}
	s.CheckDone(9, "pass", nil, nil)
	if s.Step(w) != "deliver" || s.Merge(10, w) || !s.Ack(10, "r", w) || !s.Merge(10, w) {
		t.Fatal("新代码需要重新确认")
	}
}
