package main

import (
	"testing"

	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/task"
)

func TestPageProjectionLeavesReplayIntact(t *testing.T) {
	s := task.New()
	page := gate.Key{Segment: 1, Contract: 1, Code: "v1"}
	s.Gate.Wait = &gate.Wait{Kind: "deliver", ID: 12, Key: &page}
	s.Gate.Rework["7"] = &page
	s.Texts["rework 7"] = "复查这一项"
	s.Gate.Open = []string{"8"}
	s.Texts["review 8"] = "眼前的意见"
	s.Decisions["taken"] = "这件事办过了"
	s.Mail[3] = "旧信"
	s.Gate.Letter = &gate.Letter{ID: 3, State: "done"}
	v := visibleState(s)
	if len(v.Decisions) != 0 || len(v.Mail) != 0 || len(v.Texts) != 1 || v.Texts["review 8"] != "眼前的意见" {
		t.Fatalf("混进旧决定、旧信、已点头文字或丢了意见：%v", v.Texts)
	}
	if len(s.Decisions) != 1 || len(s.Mail) != 1 || len(s.Texts) != 2 {
		t.Fatal("裁判忘了办过的事")
	}
	next := page
	next.Code = "v2"
	s.Gate.Wait.Key = &next
	if visibleState(s).Texts["rework 7"] != "复查这一项" {
		t.Fatal("换页必须重新点头")
	}
}
