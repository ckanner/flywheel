package replay

import (
	"fmt"
	"io"
	"strings"

	"github.com/ckanner/flywheel/internal/converge"
)

func short(a string) string {
	switch a {
	case converge.ActionContinue:
		return "继续"
	case converge.ActionEscalate:
		return "**升档**"
	case converge.ActionAskUser:
		return "**找你**"
	case converge.ActionPass:
		return "通过"
	}
	return a
}

func trail(steps []LaneStep) string {
	var parts []string
	for _, s := range steps {
		x := short(s.Decision.Action)
		if s.Decision.Pattern != "" {
			x += "(" + s.Decision.Pattern + ")"
		}
		parts = append(parts, s.Label+" "+x)
	}
	return strings.Join(parts, " → ")
}

func verdictLetters(vs []string, firstPass int) string {
	var b strings.Builder
	for i, v := range vs {
		if i > firstPass {
			b.WriteString("·")
		}
		switch v {
		case "return":
			b.WriteString("R")
		case "verification-gap":
			b.WriteString("V")
		case "pass":
			b.WriteString("P")
		default:
			b.WriteString("?")
		}
	}
	return b.String()
}

func laneTrails(pr PacketReplay) string {
	var parts []string
	for _, lane := range []string{converge.KindCode, converge.KindContract} {
		if steps, ok := pr.Lanes[lane]; ok {
			name := "开发"
			if lane == converge.KindContract {
				name = "架构"
			}
			parts = append(parts, name+"："+trail(steps))
		}
	}
	return strings.Join(parts, "；")
}

// RenderHistory writes hypothesis 3.
func RenderHistory(w io.Writer, h *HistoryReport) {
	fmt.Fprintf(w, "## 假设 3：历史两个任务的包评审\n\n读到 %d 次包评审。判定全部由 converge.Ledger.Commit 和 converge.EvaluateProgress 做，ExpectedRounds=3，ChurnWindow=3；历史没有每一轮动过的行，新成立的一律按“出在刚改过的代码上”算。\n\n", h.RawCount)
	fmt.Fprintf(w, "| 任务 | 包 | 历史轮次 | D：逐串判定 | D 升档/找你 | DC 升档/找你 | D 通过于 | 历史通过于 | 开发串超预期 |\n|---|---|---|---|---|---|---|---|---|\n")
	var dEsc, dAsk, cEsc, cAsk, mismatch int
	for i, d := range h.D {
		dc := h.DC[i]
		hist := fmt.Sprintf("r%d", d.FirstPass+1)
		if d.Verdicts[d.FirstPass] != "pass" {
			hist = "—"
		}
		if d.PassLabel() != hist {
			mismatch++
		}
		dEsc, dAsk = dEsc+d.Count(converge.ActionEscalate), dAsk+d.Count(converge.ActionAskUser)
		cEsc, cAsk = cEsc+dc.Count(converge.ActionEscalate), cAsk+dc.Count(converge.ActionAskUser)
		over := "否"
		if d.OverExpected() {
			over = "是"
		}
		fmt.Fprintf(w, "| %s | %s | %s | %s | %d/%d | %d/%d | %s | %s | %s |\n", d.Task, d.Packet, verdictLetters(d.Verdicts, d.FirstPass), laneTrails(d),
			d.Count(converge.ActionEscalate), d.Count(converge.ActionAskUser), dc.Count(converge.ActionEscalate), dc.Count(converge.ActionAskUser), d.PassLabel(), hist, over)
	}
	fmt.Fprintf(w, "\n合计：%d 个包。D 升档 %d、找你 %d；DC 升档 %d、找你 %d。判定的通过轮和历史通过轮不一致的包：%d 个。\n\n", len(h.D), dEsc, dAsk, cEsc, cAsk, mismatch)
	kinds := map[string]int{}
	for _, x := range h.Diags {
		kinds[x.Kind]++
	}
	fmt.Fprintf(w, "历史回执的缺口（D）：")
	for _, k := range sortedKeys(kinds) {
		fmt.Fprintf(w, "%s %d 处；", k, kinds[k])
	}
	fmt.Fprintf(w, "unreported 一律按仍在记，minor-reclass 按撤回记。\n\n")
	var segs, pEsc, pAsk int
	for _, s := range h.Plans {
		segs++
		for _, st := range s.Steps {
			switch st.Decision.Action {
			case converge.ActionEscalate:
				pEsc++
			case converge.ActionAskUser:
				pAsk++
			}
		}
	}
	fmt.Fprintf(w, "方案评审（补充）：%d 段，升档 %d，找你 %d。\n\n", segs, pEsc, pAsk)
	for _, s := range h.Plans {
		fmt.Fprintf(w, "- %s %s 段%d：%s\n", s.Task, s.Kind, s.Seg, trail(s.Steps))
	}
	fmt.Fprintln(w)
}

func h2Row(w io.Writer, name string, fs []H2Finding, lenient bool) {
	und, noev, loc := 0, 0, 0
	var keep, drop [3]int
	for _, f := range fs {
		t1 := f.Strict
		if lenient {
			t1 = f.Lenient
		}
		switch t1 {
		case "undeterminable":
			und++
			continue
		case "no-evidence":
			noev++
			continue
		}
		loc++
		for l := 0; l < 3; l++ {
			if f.Tier[l] {
				keep[l]++
			} else {
				drop[l]++
			}
		}
	}
	pct := 0.0
	if len(fs) > 0 {
		pct = 100 * float64(und) / float64(len(fs))
	}
	fmt.Fprintf(w, "| %s | %d | %d（%.0f%%） | %d | %d | %d/%d | %d/%d | %d/%d |\n", name, len(fs), und, pct, noev, loc, keep[0], drop[0], keep[1], drop[1], keep[2], drop[2])
}

func countBy(fs []H2Finding, key func(H2Finding) string) string {
	m := map[string]int{}
	for _, f := range fs {
		m[key(f)]++
	}
	var parts []string
	for _, k := range sortedKeys(m) {
		parts = append(parts, fmt.Sprintf("%s %d", k, m[k]))
	}
	return strings.Join(parts, "，")
}

// RenderH2 writes hypothesis 2.
func RenderH2(w io.Writer, r *H2Report) {
	fmt.Fprintf(w, "## 假设 2：两条门槛\n\n包评审阻塞级意见按“包+编号”去重、取第一次出现；另有 minor 首次出现 %d 条、advisory %d 条、首次出现就已解决的 %d 条，不计。\n\n", r.MinorFirst, r.Advisory, r.FirstResolved)
	scopes := []struct {
		name string
		keep func(H2Finding) bool
	}{
		{"首版前两个里程碑", func(f H2Finding) bool { return f.Task == "v1" && (f.Milestone == "M-01" || f.Milestone == "M-02") }},
		{"首版全部", func(f H2Finding) bool { return f.Task == "v1" }},
		{"第二版全部", func(f H2Finding) bool { return f.Task == "v2" }},
		{"两个任务合计", func(H2Finding) bool { return true }},
	}
	head := "| 范围 | 条数 | 无法判断 | 证据为空 | 可定位 | 只认编号：留/降 | 加缺陷类：留/降 | 再加无编号契约出处：留/降 |\n|---|---|---|---|---|---|---|---|\n"
	for _, lenient := range []bool{false, true} {
		if lenient {
			fmt.Fprintf(w, "\n宽口径（另认 target 文件配裸行号、任务包第几行、章节号）：\n\n%s", head)
		} else {
			fmt.Fprintf(w, "严口径（证据文本里抽得到“文件+行号”）：\n\n%s", head)
		}
		for _, sc := range scopes {
			var sub []H2Finding
			for _, f := range r.Packets {
				if sc.keep(f) {
					sub = append(sub, f)
				}
			}
			h2Row(w, sc.name, sub, lenient)
		}
	}
	late := 0
	for _, f := range r.Packets {
		if f.FirstRound >= 2 {
			late++
		}
	}
	fmt.Fprintf(w, "\n第 2 轮起才第一次出现的阻塞级意见：%d 条。\n\n", late)
	fmt.Fprintf(w, "按现行条文原样执行（converge.CheckEvidence / CheckBasis）：\n\n- 包评审门槛一：%s\n- 包评审门槛二（只认本包的包级条目，历史上没有）：%s\n- 方案评审门槛一：%s\n- 方案评审门槛二（任务级编号）：%s\n\n",
		countBy(r.Packets, func(f H2Finding) string { return f.Gate1Now }), countBy(r.Packets, func(f H2Finding) string { return f.Gate2Now }),
		countBy(r.Plans, func(f H2Finding) string { return f.Gate1Now }), countBy(r.Plans, func(f H2Finding) string { return f.Gate2Now }))
	fmt.Fprintf(w, "方案评审（设计、拆包计划）：\n\n%s", head)
	h2Row(w, "严口径", r.Plans, false)
	h2Row(w, "宽口径", r.Plans, true)
	fmt.Fprintln(w)
}

// RenderScenarios writes the constructed sequences.
func RenderScenarios(w io.Writer, rs []ScenarioResult) {
	fmt.Fprintf(w, "## 构造序列\n\n每一组都整条走 converge.Ledger.Review：回执、逐字引文、由差别算出的改动行。ExpectedRounds=3，ChurnWindow=3。\n\n")
	for _, r := range rs {
		ok := "和预期一致"
		if len(r.Mismatch) > 0 {
			ok = "**不一致**：" + strings.Join(r.Mismatch, "；")
		}
		fmt.Fprintf(w, "### %s\n\n预期出处：%s。结果：%s。\n\n| 轮 | 说明 | 判定 | 新成立 / 其中在改动行上 | 降为建议 | 超预期标记 |\n|---|---|---|---|---|---|\n", r.Scenario.Name, r.Scenario.Source, ok)
		for i, s := range r.Steps {
			d := s.Decision
			x := short(d.Action)
			if d.Pattern != "" {
				x += "(" + d.Pattern + ")"
			}
			var downs []string
			for _, dg := range r.Downgrade[i] {
				downs = append(downs, dg.ID+":"+dg.Reason)
			}
			flag := ""
			if d.OverExpected {
				flag = "是"
			}
			fmt.Fprintf(w, "| %s | %s | %s | %d / %d | %s | %s |\n", s.Label, r.Notes[i], x, len(s.Round.NewAdmitted), len(s.Round.NewOnChanged), strings.Join(downs, " "), flag)
		}
		fmt.Fprintln(w)
	}
}

func closeText(c *converge.CloseResult) string {
	if c == nil {
		return ""
	}
	s := c.Status
	if len(c.Hunks) > 0 {
		var hs []string
		for _, h := range c.Hunks {
			v := "抓住"
			switch {
			case !h.Applied:
				v = "打不上"
			case !h.Ran:
				v = "没跑完"
			case h.Passed:
				v = "仍通过"
			}
			hs = append(hs, fmt.Sprintf("块%d %s", h.Index, v))
		}
		s += "（整份抓住；" + strings.Join(hs, "，") + "）"
	}
	return s
}

func recordedClosure(rr RoundReplay, id string) string {
	var parts []string
	for _, c := range rr.Recorded.Closure {
		if c.ID != id {
			continue
		}
		x := c.Source + ":" + c.Result
		for _, h := range c.HunksAlone {
			v := "抓住"
			if h.StillPassesAlone {
				v = "仍通过"
			}
			x += fmt.Sprintf(" 块%d %s", h.Index, v)
		}
		parts = append(parts, x)
	}
	return strings.Join(parts, "；")
}

func reasonCodes(rs []converge.ReturnReason) string {
	var s []string
	for _, r := range rs {
		s = append(s, r.Code+" "+r.ID)
	}
	return strings.Join(s, "；")
}

// RenderTrials writes the trial C / C2 replay.
func RenderTrials(w io.Writer, ps []ProductReplay) {
	fmt.Fprintf(w, "## 试验丙、丙补的记录回放\n\n")
	for _, p := range ps {
		fmt.Fprintf(w, "### %s / %s\n\n", p.Run, p.ID)
		if p.Err != "" {
			fmt.Fprintf(w, "回放失败：%s\n\n", p.Err)
			continue
		}
		how := "记录里有"
		if p.Round1Computed {
			how = "从 a- 快照的副本算出"
		}
		fmt.Fprintf(w, "第 1 轮内容 `%s`（%s）。打改动跑检查 %d 次，在没改的副本上先跑检查 %d 次，其中按试验的规则因 vitest 超时重跑 %d 次。试验当时的结局：%s，通过于第 %d 轮。\n\n", short8(p.Round1Tree), how, p.MutationRuns, p.BaselineRuns, p.TimeoutReruns, p.Recorded.Outcome, p.Recorded.PassRound)
		for _, rr := range p.Rounds {
			fmt.Fprintf(w, "**第 %d 轮** 候选 `%s`", rr.N, short8(rr.Tree))
			if rr.N > 1 {
				fmt.Fprintf(w, "，动过 %d 个文件、%d 行", len(rr.Changes.Changed), rr.ChangedLines)
			}
			fmt.Fprintf(w, "\n\n")
			for _, x := range rr.Receipts {
				tag := fmt.Sprintf("回执 %d", x.Seq)
				if x.Amended {
					tag += "（回放补了“仍在”的说明）"
				}
				switch {
				case len(x.Result.Unverifiable) > 0:
					fmt.Fprintf(w, "- %s：**核对不了**，%s，不判。试验当时：%s\n", tag, unverifiableText(x.Result.Unverifiable), orNone(x.RecordedReturn))
				case x.Result.Returned:
					fmt.Fprintf(w, "- %s：**退回**，%s。试验当时：%s\n", tag, reasonCodes(x.Result.Reasons), orNone(x.RecordedReturn))
				default:
					fmt.Fprintf(w, "- %s：收下。试验当时：%s\n", tag, orNone(x.RecordedReturn))
				}
			}
			if rr.Stuck != "" {
				fmt.Fprintf(w, "- 回放到此为止：%s\n", rr.Stuck)
			}
			acc := rr.lastAccepted()
			if acc == nil {
				fmt.Fprintln(w)
				continue
			}
			res := acc.Result
			if len(res.Carried) > 0 {
				fmt.Fprintf(w, "\n| 编号 | 评审报 | 引擎（整份/每块） | 回放结论 | 试验当时：报/引擎/结论 | 试验当时的核对 |\n|---|---|---|---|---|---|\n")
				for _, c := range res.Carried {
					rep, eng, fin := rr.recordedFinal(c.ID)
					fmt.Fprintf(w, "| %s | %s | %s | %s | %s/%s/%s | %s |\n", c.ID, c.Reported, closeText(c.Close), c.Final, rep, eng, fin, recordedClosure(rr, c.ID))
				}
			}
			if len(res.New) > 0 {
				fmt.Fprintf(w, "\n| 新提 | 进哪串 | 回放：成立/途径/在改动行上/降级 | 试验当时 |\n|---|---|---|---|\n")
				for _, n := range res.New {
					rec := ""
					for _, x := range rr.Recorded.New {
						if x.ID == n.Finding.ID {
							rec = fmt.Sprintf("成立=%v %s 在改过的文件上=%v", x.Admitted, x.Category, x.TargetOnChanged)
						}
					}
					if rr.N == 1 {
						for _, x := range p.Round1Recorded {
							if x.ID == n.Finding.ID {
								rec = fmt.Sprintf("试验甲：成立=%v 测试强度=%v %s", x.Admitted, x.TestStrength, x.Downgrade)
							}
						}
					}
					dg := ""
					if n.Admission.Downgrade != nil {
						dg = n.Admission.Downgrade.Reason
					}
					onFile := false
					for _, e := range n.Finding.Evidence {
						onFile = onFile || containsStr(rr.Changes.Changed, e.Path)
					}
					fmt.Fprintf(w, "| %s | %s | %v/%s/%v/%s（按文件判：%v） | %s |\n", n.Finding.ID, n.Lane, n.Admission.Admitted, n.Admission.Via, n.Admission.OnChanged, dg, onFile, rec)
				}
			}
			var ds []string
			for _, k := range sortedKeys(res.Decisions) {
				d := res.Decisions[k]
				ds = append(ds, fmt.Sprintf("%s %s%s", k, d.Action, pat(d.Pattern)))
			}
			fmt.Fprintf(w, "\n判定：%s。试验当时：%s%s。", strings.Join(ds, "，"), rr.Recorded.Decision.Action, pat(rr.Recorded.Decision.Pattern))
			if len(res.Advice) > 0 {
				var as []string
				for _, a := range res.Advice {
					as = append(as, a.ID+"("+a.Source+")")
				}
				fmt.Fprintf(w, " 记为建议：%s。", strings.Join(as, " "))
			}
			if len(res.Distinct) > 0 {
				var us []string
				for _, u := range res.Distinct {
					us = append(us, fmt.Sprintf("%s≠%s(同目标同依据：%s)", u.ID, u.From, orNone(u.Waived)))
				}
				fmt.Fprintf(w, " 记下 distinct-from：%s。", strings.Join(us, " "))
			}
			fmt.Fprintf(w, "\n\n")
		}
	}
}

func pat(p string) string {
	if p == "" {
		return ""
	}
	return ":" + p
}

func short8(s string) string {
	if len(s) > 8 {
		return s[:8]
	}
	return s
}

func orNone(l []string) string {
	if len(l) == 0 {
		return "无"
	}
	return strings.Join(l, "；")
}
