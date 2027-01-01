package gate

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestLateKnock(t *testing.T) {
	s := New(1)
	w := Seen{}
	s.Step(w)
	s.Step(Seen{Lost: true})
	l := s.Letter
	s.TurnStarted("late", l.ID, 2)
	s.TurnStopped("late", false, w)
	if l.State != "knocked" || l.Tries != 1 || l.Lost != 0 || s.Step(w) != "" {
		t.Fatalf("迟到的一轮停下后应继续等第二次敲门 %+v", l)
	}
	s.TurnStarted("late", l.ID, 2)
	s.TurnStarted("next", l.ID, 3)
	s.TurnStopped("next", true, w)
	if l.State != "new" || !slices.Equal(l.Knocks, []int{2, 3}) ||
		!slices.Equal(l.Used, []int{2, 3}) || !slices.Equal(l.Turns, []string{"late", "next"}) {
		t.Fatalf("重复通知不应占掉下一轮 %+v", l)
	}
	s.TurnStarted("again", l.ID, 2)
	if l.State != "received" || l.Turn != "again" {
		t.Fatal("收到过但没办完的信，旧敲门也能开始新一轮")
	}
}

func TestQuestionVoidsUnfinishedLetter(t *testing.T) {
	s := New(1)
	w := Seen{}
	s.Step(w)
	l := s.Letter
	s.TurnStarted("t", l.ID, l.Knock)
	s.TurnStopped("t", true, w)
	if s.Step(Seen{Question: &Question{s.Contract}}) != "ask" || s.Step(w) != "" || l.State != "void" {
		t.Fatal("等答题时应作废没办完的信")
	}
	s.TurnStarted("late", l.ID, l.Knock)
	if l.State != "void" || s.Wait == nil || !s.Answer(s.Wait.ID, "hold", w) {
		t.Fatal("迟到的通知不能重新办信，题应保留")
	}
	s.Resume()
	if s.Step(w) != "" || s.Wait == nil || !s.Answer(s.Wait.ID, "ok", w) || s.Wait != nil {
		t.Fatal("继续后仍要等答题")
	}
}

func TestQuotaStopsCheck(t *testing.T) {
	s := New(1)
	w := Seen{Receipt: func(int) bool { return true }}
	s.Step(w)
	s.Step(w)
	n := s.Check.N
	s.QuotaOut()
	s.CheckDone(n, "pass", nil, nil)
	if s.Check != nil || s.Last != nil || s.Step(w) != "" {
		t.Fatal("等额度时应停查，迟到的结果不算")
	}
	s.QuotaBack()
	if s.Step(w) != "check" || s.Check.N == n {
		t.Fatal("额度恢复后应重新查")
	}
}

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

func TestThirdNotificationCannotOfferThirdTurn(t *testing.T) {
	for _, receipt := range []bool{false, true} {
		s := New(1)
		w := Seen{Session: "idle"}
		s.Step(w)
		l := s.Letter
		s.TurnStarted("first", l.ID, l.Knock)
		s.TurnStopped("first", false, w)
		if s.Step(w) != "knock" {
			t.Fatal("second opportunity missing")
		}
		second := l.Knock
		if s.Step(Seen{Session: "idle", Lost: true}) != "knock" || l.Knock == second {
			t.Fatal("late notification missing")
		}
		s.TurnStarted("second", l.ID, second)
		s.TurnStopped("second", false, w)
		if l.State != "knocked" || l.Tries != 2 {
			t.Fatal("unconfirmed newer notification expected", l)
		}
		w.Receipt = func(n int) bool { return receipt && n == l.ID }
		action := s.Step(w)
		if receipt {
			if l.State != "done" || len(s.Todo) != 0 || s.Wait != nil {
				t.Fatal("receipt lost at the boundary", l)
			}
			continue
		}
		if action != "ask" || s.Wait == nil || s.Wait.Arg != "noreceipt" || l.State != "void" || len(s.Todo) != 1 {
			t.Fatal("expected intervention", action, l, s.Wait)
		}
		s.TurnStarted("third", l.ID, l.Knock)
		if l.State != "void" || len(l.Used) != 2 {
			t.Fatal("third notification revived the letter", l)
		}
		if !s.Unstick(s.Wait.ID, "keep", "", w) || s.Step(w) != "knock" || s.Letter.ID == l.ID || s.Letter.Tries != 0 {
			t.Fatal("human decision must reopen the work", s.Letter)
		}
	}
}
