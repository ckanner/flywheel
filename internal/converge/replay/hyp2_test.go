package replay

import (
	"reflect"
	"strings"
	"testing"
)

func TestReplayH2Fixture(t *testing.T) {
	tasks, ft := loadFixture(t)
	r, err := ReplayH2(tasks, ft)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]H2Finding{}
	for _, f := range r.Packets {
		byID[f.Scope+"/"+f.ID] = f
	}
	// F-1: file+line in the text, R-01 cited, "丢失" is a data-loss keyword.
	f1 := byID["P2/F-1"]
	if f1.Strict != "locatable" || f1.Tier != [3]bool{true, true, true} || f1.Gate1Now != "evidence-mismatch" || f1.Gate2Now != "passes" {
		t.Errorf("F-1: %+v", f1)
	}
	// F-2: only a bare line number, no target file: undeterminable under both.
	if f2 := byID["P2/F-2"]; f2.Strict != "undeterminable" || f2.Lenient != "undeterminable" || f2.Gate1Now != "no-evidence" {
		t.Errorf("F-2: %+v", f2)
	}
	// F-9: "任务包第 7 行" → lenient locatable; contract reference only.
	if f9 := byID["P4/F-9"]; f9.Strict != "undeterminable" || f9.Lenient != "locatable" || f9.Tier != [3]bool{false, false, true} || f9.Gate2Now != "no-basis" {
		t.Errorf("F-9: %+v", f9)
	}
	// Free text: P1-a's reason exists; P1-b points past the reasons list.
	if a, b := byID["P1/P1-a"], byID["P1/P1-b"]; a.Strict != "undeterminable" || b.Strict != "no-evidence" || a.Source != "freetext" {
		t.Errorf("free text: %+v %+v", a, b)
	}
	if x := byID["P1/X-1"]; x.FirstRound != 3 || x.Tier[1] != true {
		t.Errorf("X-1 (crash keyword, first seen in round 3): %+v", x)
	}
	if r.MinorFirst != 1 || r.FirstResolved == 0 || r.Advisory == 0 {
		t.Errorf("counts: %+v", r)
	}
	if len(r.Plans) != 2 || r.Plans[0].ID != "D-1" || r.Plans[0].Strict != "locatable" || r.Plans[0].Gate1Now != "passes" || r.Plans[0].Gate2Now != "passes" || r.Plans[1].Strict != "no-evidence" {
		t.Errorf("plans: %+v", r.Plans)
	}
	var sb strings.Builder
	RenderH2(&sb, r)
	for _, want := range []string{"严口径", "宽口径", "| 两个任务合计 | 8 |", "按现行条文原样执行", "| 严口径 | 2 |"} {
		if !strings.Contains(sb.String(), want) {
			t.Errorf("render lacks %q:\n%s", want, sb.String())
		}
	}
	var empty strings.Builder
	h2Row(&empty, "none", nil, false)
	if !strings.Contains(empty.String(), "| none | 0 | 0（0%）") {
		t.Errorf("empty row: %s", empty.String())
	}
}

func TestClassifiers(t *testing.T) {
	ec := classifyEvidence("见 src/a.ts:3-5 与 lib/b.mjs 的第 9 行；另 :12 和 第 4 行，任务包第 7 行，`npm run test` `echo x`，§3.2 第 4 节", "src/t.ts", "task-packet-P.md")
	if !reflect.DeepEqual(ec.FileLines, []fileLine{{"src/a.ts", 3, 5}, {"lib/b.mjs", 9, 0}}) {
		t.Errorf("file lines: %+v", ec.FileLines)
	}
	if len(ec.TargetLines) != 5 || ec.TargetLines[4].Path != "task-packet-P.md" || !ec.BareLines {
		t.Errorf("target lines: %+v", ec.TargetLines)
	}
	if !reflect.DeepEqual(ec.Commands, []string{"npm run test"}) || len(ec.Sections) != 2 {
		t.Errorf("commands/sections: %+v %+v", ec.Commands, ec.Sections)
	}
	for in, want := range map[string]string{"src/a.ts:3": "src/a.ts", "src/a.ts": "src/a.ts", "docs/x.md：": "docs/x.md", "M-01": "", "notes:": ""} {
		if got := targetFile(in); got != want {
			t.Errorf("targetFile(%q)=%q", in, got)
		}
	}
	bc := classifyBasis("R-01 R-01 R-99 回归测试 违反契约", "回归测试 很好", map[string]bool{"R-01": true})
	if !reflect.DeepEqual(bc.Criteria, []string{"R-01"}) || bc.DefectClass != "" || !bc.ContractRefs {
		t.Errorf("basis: %+v", bc)
	}
	if b := classifyBasis("x", "破坏了原有功能", nil); b.DefectClass != "regression" {
		t.Errorf("regression: %+v", b)
	}
	if !sectionInTarget("M-01 拆分") || sectionInTarget("plain") {
		t.Error("sectionInTarget")
	}
	if _, ok := (anySection{}).SectionText("x"); ok {
		t.Error("anySection text")
	}
	if _, _, known := (anySection{}).Coverage("x"); known || len((anySection{}).Split().Packets) != 0 {
		t.Error("anySection coverage")
	}
}
