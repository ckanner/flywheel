package replay

import (
	"errors"
	"fmt"
	"strings"

	"github.com/ckanner/flywheel/internal/converge"
)

// Constructed sequences (plan.md 15 hypothesis 3, tech-design 4.7): each runs
// end to end through converge.Ledger.Review with real receipts, quotes checked
// against an in-memory candidate and changed lines computed from a diff.

type fresh struct {
	id      string
	changed bool // cited line changed this round
	repro   bool // carries a repro that fails
}

type step struct {
	closes, stays, recur []string
	fresh                []fresh
	note                 string
}

// Scenario is one constructed sequence with the actions the plan predicts.
type Scenario struct {
	Name, Source string
	Steps        []step
	Expected     []string
}

// ScenarioResult is a scenario's run.
type ScenarioResult struct {
	Scenario  Scenario
	Steps     []LaneStep
	Notes     []string
	Downgrade [][]converge.Downgrade
	Mismatch  []string
}

func freshN(prefix string, from, to int, changed, repro bool) []fresh {
	var out []fresh
	for i := from; i <= to; i++ {
		out = append(out, fresh{id: fmt.Sprintf("%s%d", prefix, i), changed: changed, repro: repro})
	}
	return out
}

func idN(prefix string, from, to int) []string {
	var out []string
	for i := from; i <= to; i++ {
		out = append(out, fmt.Sprintf("%s%d", prefix, i))
	}
	return out
}

// Scenarios returns the constructed sequences.
func Scenarios() []Scenario {
	abc := []fresh{{id: "A"}, {id: "B"}, {id: "C"}}
	s := []Scenario{
		{Name: "1 一条都不关", Source: "plan 15 假设 3：一条都没关的那一轮升档；升过档再出现就找你（5.2 第 5 条）",
			Steps: []step{
				{fresh: abc, note: "A、B、C 成立"},
				{stays: []string{"A", "B", "C"}, note: "三条都还在"},
				{stays: []string{"A", "B", "C"}, note: "三条都还在"},
			}, Expected: []string{"continue", "escalate", "ask-user"}},
		{Name: "2 关了又复发", Source: "plan 15 假设 3：复发的那一轮升档；升过档后再复发就找你",
			Steps: []step{
				{fresh: abc, note: "A、B、C 成立"},
				{closes: []string{"A"}, stays: []string{"B", "C"}, note: "关掉 A"},
				{closes: []string{"B"}, stays: []string{"C"}, recur: []string{"A"}, note: "关掉 B，A 复发"},
				{closes: []string{"A", "C"}, recur: []string{"B"}, note: "关掉 A、C，B 复发"},
			}, Expected: []string{"continue", "continue", "escalate", "ask-user"}},
		{Name: "3 每轮关一条、又在刚改的行上新增一条", Source: "plan 15 假设 3：连续新增的第三轮升档（ChurnWindow=3，第一轮不算，所以是第 4 轮）",
			Steps: []step{
				{fresh: abc, note: "A、B、C 成立"},
				{closes: []string{"A"}, stays: []string{"B", "C"}, fresh: []fresh{{id: "D", changed: true}}, note: "关 A，刚改的行上新增 D"},
				{closes: []string{"B"}, stays: []string{"C", "D"}, fresh: []fresh{{id: "E", changed: true}}, note: "关 B，新增 E"},
				{closes: []string{"C"}, stays: []string{"D", "E"}, fresh: []fresh{{id: "F", changed: true}}, note: "关 C，新增 F"},
				{closes: []string{"D"}, stays: []string{"E", "F"}, fresh: []fresh{{id: "G", changed: true}}, note: "关 D，新增 G"},
			}, Expected: []string{"continue", "continue", "continue", "escalate", "ask-user"}},
		{Name: "3' 同 3，但第 3 轮新增的那条出在没动过的行上（附了会失败的复现）", Source: "plan 5.2 第 5 条：中间有一轮不是这种形态就重新算（这一轮没有任何一条在刚改的行上）",
			Steps: []step{
				{fresh: abc, note: "A、B、C 成立"},
				{closes: []string{"A"}, stays: []string{"B", "C"}, fresh: []fresh{{id: "D", changed: true}}, note: "关 A，刚改的行上新增 D"},
				{closes: []string{"B"}, stays: []string{"C", "D"}, fresh: []fresh{{id: "E", repro: true}}, note: "关 B，没动过的行上新增 E（复现失败，成立）"},
				{closes: []string{"C"}, stays: []string{"D", "E"}, fresh: []fresh{{id: "F", changed: true}}, note: "关 C，新增 F"},
				{closes: []string{"D"}, stays: []string{"E", "F"}, fresh: []fresh{{id: "G", changed: true}}, note: "关 D，新增 G"},
			}, Expected: []string{"continue", "continue", "continue", "continue", "continue"}},
		{Name: "3'' 同 3，但第 3 轮另有一条靠复现成立、出在没动过的行上", Source: "2026-12-07 定：窗口里每轮至少一条落在刚改过的行上就算；同一轮另有一条靠复现成立的，不改变“修改引出了新问题”",
			Steps: []step{
				{fresh: abc, note: "A、B、C 成立"},
				{closes: []string{"A"}, stays: []string{"B", "C"}, fresh: []fresh{{id: "D", changed: true}}, note: "关 A，刚改的行上新增 D"},
				{closes: []string{"B"}, stays: []string{"C", "D"}, fresh: []fresh{{id: "E", changed: true}, {id: "E2", repro: true}}, note: "关 B，刚改的行上新增 E，没动过的行上另有 E2（复现失败，成立）"},
				{closes: []string{"C"}, stays: []string{"D", "E", "E2"}, fresh: []fresh{{id: "F", changed: true}}, note: "关 C，新增 F"},
				{closes: []string{"D"}, stays: []string{"E", "E2", "F"}, fresh: []fresh{{id: "G", changed: true}}, note: "关 D，新增 G"},
			}, Expected: []string{"continue", "continue", "continue", "escalate", "ask-user"}},
	}
	// 4a: 12 → 10 → 8 … only closing.
	var a []step
	var ea []string
	open := idN("F", 1, 12)
	a = append(a, step{fresh: freshN("F", 1, 12, false, false), note: "12 条成立"})
	ea = append(ea, "continue")
	for len(open) > 0 {
		a = append(a, step{closes: open[:2], stays: open[2:], note: fmt.Sprintf("关 2 条，余 %d 条", len(open)-2)})
		open = open[2:]
		if len(open) == 0 {
			ea = append(ea, "pass")
		} else {
			ea = append(ea, "continue")
		}
	}
	s = append(s, Scenario{Name: "4a 12、10、8……每轮只关不增", Source: "plan 5.4：有 12 条真问题、每轮关掉两三条，它是在收敛，不拦；超过预期轮数只打标记", Steps: a, Expected: ea})
	// 4b: 12, 10, 8 where the later findings are all on just-changed lines.
	s = append(s, Scenario{Name: "4b 12、10、8，后两轮的新意见全部出在刚改过的行上", Source: "comparison 第四部分情况一：每轮都有能复现的新问题就继续修；连续 3 轮如此先升档",
		Steps: []step{
			{fresh: freshN("F", 1, 12, false, false), note: "12 条成立"},
			{closes: idN("F", 1, 8), stays: idN("F", 9, 12), fresh: freshN("N", 1, 6, true, false), note: "关 8，留 4，刚改的行上新增 6 → 10"},
			{closes: append(idN("F", 9, 10), idN("N", 1, 4)...), stays: []string{"F11", "F12", "N5", "N6"}, fresh: freshN("M", 1, 4, true, false), note: "关 6，留 4，新增 4 → 8"},
			{closes: []string{"F11", "F12", "N5", "M1"}, stays: []string{"N6", "M2", "M3", "M4"}, fresh: freshN("K", 1, 2, true, false), note: "假设第 4 轮同一形态：关 4，留 4，新增 2 → 6"},
		}, Expected: []string{"continue", "continue", "continue", "escalate"}})
	// 4c: same raw counts, but the later findings land on untouched lines
	// without a repro: admission turns them into advice.
	s = append(s, Scenario{Name: "4c 12、10、8，后两轮的新意见出在没动过的行上、没有复现", Source: "comparison 第四部分情况一“合并后的规则”：后面轮次没动过的代码上、写不出复现的新意见全部降为建议，不挡路；原来留下的关掉就通过（comparison 估第 2 到第 3 轮通过，前提是第 1 轮门槛先筛掉大部分，这里按最不利假设 12 条全部成立，留下的 2 条第 4 轮才关）",
		Steps: []step{
			{fresh: freshN("F", 1, 12, false, false), note: "12 条成立"},
			{closes: idN("F", 1, 8), stays: idN("F", 9, 12), fresh: freshN("N", 1, 6, false, false), note: "回报 F9–F12 仍在；新提 6 条（原计数 10）"},
			{closes: idN("F", 9, 10), stays: []string{"F11", "F12"}, fresh: freshN("M", 1, 4, false, false), note: "回报 F11、F12 仍在；新提 4 条（原计数 8）"},
			{closes: []string{"F11", "F12"}, note: "假设第 4 轮 F11、F12 也关了"},
		}, Expected: []string{"continue", "continue", "continue", "pass"}})
	return s
}

// scenarioRepo is the in-memory candidate: src/a.ts with numbered lines.
type scenarioRepo map[string]string

func (r scenarioRepo) ReadFile(p string) ([]byte, error) {
	s, ok := r[p]
	if !ok {
		return nil, errors.New("not in the candidate")
	}
	return []byte(s), nil
}

// RunScenario runs one sequence through a fresh ledger.
func RunScenario(sc Scenario) ScenarioResult {
	res := ScenarioResult{Scenario: sc}
	var b strings.Builder
	for i := 1; i <= 400; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	repo := scenarioRepo{"src/a.ts": b.String()}
	// Each constructed finding is a distinct problem: it cites its own line
	// and its own criterion, so none looks like a renamed earlier one.
	var crit []converge.PacketCriterion
	for i := 1; i <= 64; i++ {
		crit = append(crit, converge.PacketCriterion{ID: fmt.Sprintf("P/A%d", i), Judge: converge.JudgeReview, Covers: []string{"R-1"}})
	}
	contract := &converge.Contract{TaskIDs: []string{"R-1"}, Packets: []converge.Packet{{ID: "P", Requirements: []string{"R-1"}, Criteria: crit}}}
	l := converge.NewLedger(converge.Scope{Artifact: "P", Milestone: "M"}, converge.Options{Main: converge.KindCode, ExpectedRounds: 3, ChurnWindow: 3})
	lines := map[string]int{}
	lineOf := func(id string) int {
		if lines[id] == 0 {
			lines[id] = len(lines) + 1
		}
		return lines[id]
	}
	ev := func(id string) []converge.Evidence {
		n := lineOf(id)
		return []converge.Evidence{{Kind: converge.EvidenceFileLines, Path: "src/a.ts", StartLine: n, EndLine: n, Quote: fmt.Sprintf("line %d", n)}}
	}
	for i, st := range sc.Steps {
		rc := converge.ReviewReceipt{Round: i + 1}
		for _, id := range st.closes {
			rc.Carried = append(rc.Carried, converge.CarriedStatus{ID: id, Status: converge.StatusResolved, Evidence: ev(id)})
		}
		for _, id := range st.stays {
			rc.Carried = append(rc.Carried, converge.CarriedStatus{ID: id, Status: converge.StatusStillOpen, Unresolved: "not fixed yet", Evidence: ev(id)})
		}
		var diff strings.Builder
		diff.WriteString("--- a/src/a.ts\n+++ b/src/a.ts\n")
		mk := func(id string, changed, repro bool) {
			f := converge.Finding{ID: id, Severity: converge.SeverityBlocker, Target: converge.Target{Kind: converge.TargetFile, Path: "src/a.ts"},
				Basis: converge.Basis{CriterionID: fmt.Sprintf("P/A%d", lineOf(id))}, Evidence: ev(id)}
			if changed {
				n := lineOf(id)
				fmt.Fprintf(&diff, "@@ -%d +%d @@\n-old %d\n+line %d\n", n, n, n, n)
			}
			if repro {
				f.Repro = &converge.Repro{Kind: "test", Cmd: "fails", Files: []converge.File{{Path: "tests/" + id + ".test.ts", Content: "x"}}}
			}
			rc.Findings = append(rc.Findings, f)
		}
		for _, id := range st.recur {
			mk(id, true, false)
		}
		for _, f := range st.fresh {
			mk(f.id, f.changed, f.repro)
		}
		ch, _ := converge.ChangesFromDiff(diff.String())
		r := l.Review(converge.ReviewInput{Receipt: rc, CandidateID: fmt.Sprintf("R%d", i+1), Changes: map[string]converge.Changes{converge.KindCode: ch},
			Context: converge.AdmitContext{Scope: "P", Contract: contract, Repo: repo,
				// The repro command is one of the packet's allowed checks (A2).
				IsAllowedCheck: func(cmd string) bool { return cmd == "fails" },
				// The repro files are new test files under tests/ (plan.md 5.2 rule 3).
				IsTestPath: func(p string) bool { return strings.HasPrefix(p, "tests/") },
				// Constructed sequences have no checking facility to break:
				// the untouched copy is taken to pass.
				RunRepro: func(rp converge.Repro) converge.ReproResult {
					return converge.ReproResult{Baseline: converge.Baseline{Ran: true, Passed: true}, Ran: true, Failed: rp.Cmd == "fails"}
				}}})
		label := fmt.Sprintf("R%d", i+1)
		if r.Returned {
			res.Mismatch = append(res.Mismatch, fmt.Sprintf("%s: receipt returned %v", label, r.Reasons))
			continue
		}
		res.Notes = append(res.Notes, st.note)
		var downs []converge.Downgrade
		for _, n := range r.New {
			if n.Admission.Downgrade != nil {
				downs = append(downs, *n.Admission.Downgrade)
			}
		}
		res.Downgrade = append(res.Downgrade, downs)
		res.Steps = append(res.Steps, LaneStep{Label: label, Round: r.Rounds[converge.KindCode], Decision: r.Decisions[converge.KindCode]})
		if got := r.Decisions[converge.KindCode].Action; i < len(sc.Expected) && got != sc.Expected[i] {
			res.Mismatch = append(res.Mismatch, fmt.Sprintf("%s: %s, expected %s", label, got, sc.Expected[i]))
		}
	}
	return res
}
