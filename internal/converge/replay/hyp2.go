package replay

import (
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/ckanner/flywheel/internal/converge"
)

// Hypothesis 2: how many historical blockers the two gates would downgrade.
// Historical findings are free text, so evidence and basis are first
// extracted with the regular expressions below (the same ones as the first
// replay, design/flywheel-2/replay/classify.go); the gate decisions are then
// made by converge.CheckEvidence and converge.CheckBasis.

const fileExt = `(?:ts|tsx|js|mjs|cjs|jsx|json|css|html|md|ya?ml|go|sh|txt|toml)`

var (
	reFileLine       = regexp.MustCompile(`([A-Za-z0-9_@~\-][A-Za-z0-9_.@~\-/]*\.` + fileExt + `)\s*[:：]\s*(\d+)(?:\s*[-–—~至]\s*(\d+))?`)
	reFileNthLine    = regexp.MustCompile(`([A-Za-z0-9_@~\-][A-Za-z0-9_.@~\-/]*\.` + fileExt + `)\s*的?\s*第\s*(\d+)`)
	reBareColon      = regexp.MustCompile(`(?:^|[\s，。、；（(])[:：](\d+)`)
	reBareNth        = regexp.MustCompile(`第\s*(\d+)(?:\s*[-–—、至]\s*\d+)*\s*行`)
	reTaskPacketLine = regexp.MustCompile(`(?:任务包|包契约|合同|契约)\s*第\s*(\d+)`)
	reSection        = regexp.MustCompile(`(?:§\s*\d+(?:\.\d+)*|第\s*\d+(?:\.\d+)*\s*节)`)
	reBacktick       = regexp.MustCompile("`([^`]+)`")
	cmdPrefix        = []string{"node ", "npm ", "npx ", "git ", "tsc", "vitest", "playwright", "./", "bash ", "sh "}
	reIDToken        = regexp.MustCompile(`\b(R-\d{2}|G\d{1,2}|SJ-\d{2}|UX-\d{1,2})\b`)
	reContractRef    = regexp.MustCompile(`契约|合同|任务包|task-packet|Design\s*§|设计\s*§|设计第|spec\.md|规格|验收标准|rubric|冻结接口|冻结契约`)
	reFileSuffix     = regexp.MustCompile(`\.` + fileExt + `$`)
)

// defectKeywords is the keyword proxy for the five defect classes; in 2.0 the
// reviewer fills defect-class and mechanism.
var defectKeywords = map[string][]string{
	"crash":       {`崩溃`, `抛出`, `抛错`, `未捕获`, `\bTypeError\b`, `\bReferenceError\b`, `异常退出`, `\bcrash`, `死循环`, `无限循环`, `卡死`},
	"data":        {`数据丢失`, `丢失`, `损坏`, `算错`, `计算错误`, `被清零`, `错误清零`, `篡改`, `越界写入`, `写入相邻`, `\bNaN\b`},
	"concurrency": {`并发`, `竞态`, `竞争条件`, `\brace\b`, `同一 ?tick`, `同帧`, `时序错误`},
	"security":    {`安全(漏洞|问题|风险)`, `不安全`, `越权`, `\bXSS\b`, `注入攻击`, `\binnerHTML\b`, `\bouterHTML\b`, `\beval\b`, `外链`, `泄漏`, `泄露`},
	"regression":  {`破坏(了)?(原有|既有|已有)`, `(原有|既有|已有)功能`, `不再能`, `退化`, `\bregression\b`, `回归`},
}

var defectRe = func() map[string][]*regexp.Regexp {
	m := map[string][]*regexp.Regexp{}
	for c, kws := range defectKeywords {
		for _, k := range kws {
			m[c] = append(m[c], regexp.MustCompile(k))
		}
	}
	return m
}()

var regressionNoise = []string{"回归测试", "回归断言", "回归用例", "回归样本", "回归保护", "防回归"}

type fileLine struct {
	Path       string
	Start, End int
}

type evidenceClass struct {
	FileLines   []fileLine
	TargetLines []fileLine
	Commands    []string
	Sections    []string
	BareLines   bool
}

func classifyEvidence(text, targetPath, taskPacket string) evidenceClass {
	var c evidenceClass
	for _, m := range reFileLine.FindAllStringSubmatch(text, -1) {
		c.FileLines = append(c.FileLines, mkLine(m[1], m[2], m[3]))
	}
	for _, m := range reFileNthLine.FindAllStringSubmatch(text, -1) {
		c.FileLines = append(c.FileLines, mkLine(m[1], m[2], ""))
	}
	stripped := reFileLine.ReplaceAllString(text, " ")
	if targetPath != "" {
		for _, m := range reBareColon.FindAllStringSubmatch(stripped, -1) {
			c.TargetLines = append(c.TargetLines, mkLine(targetPath, m[1], ""))
		}
		for _, m := range reBareNth.FindAllStringSubmatch(stripped, -1) {
			if !reTaskPacketLine.MatchString(m[0]) {
				c.TargetLines = append(c.TargetLines, mkLine(targetPath, m[1], ""))
			}
		}
	}
	for _, m := range reTaskPacketLine.FindAllStringSubmatch(text, -1) {
		c.TargetLines = append(c.TargetLines, mkLine(taskPacket, m[1], ""))
	}
	c.BareLines = reBareColon.MatchString(stripped) || reBareNth.MatchString(stripped)
	for _, m := range reBacktick.FindAllStringSubmatch(text, -1) {
		s := strings.TrimSpace(m[1])
		for _, p := range cmdPrefix {
			if strings.HasPrefix(s, p) {
				c.Commands = append(c.Commands, s)
				break
			}
		}
	}
	c.Sections = reSection.FindAllString(text, -1)
	return c
}

func mkLine(p, a, b string) fileLine {
	s, _ := strconv.Atoi(a)
	e, _ := strconv.Atoi(b)
	return fileLine{Path: p, Start: s, End: e}
}

// targetFile: historical targets are "path:line" strings.
func targetFile(target string) string {
	if m := reFileLine.FindStringSubmatch(target); m != nil {
		return m[1]
	}
	t := strings.TrimSpace(target)
	if i := strings.LastIndexAny(t, ":："); i > 0 {
		t = t[:i]
	}
	if reFileSuffix.MatchString(t) {
		return t
	}
	return ""
}

type basisClass struct {
	Criteria     []string
	DefectClass  string
	ContractRefs bool
}

func classifyBasis(text, defectText string, ids map[string]bool) basisClass {
	var b basisClass
	seen := map[string]bool{}
	for _, id := range reIDToken.FindAllString(text, -1) {
		if !seen[id] && ids[id] {
			b.Criteria = append(b.Criteria, id)
		}
		seen[id] = true
	}
	clean := defectText
	for _, n := range regressionNoise {
		clean = strings.ReplaceAll(clean, n, "")
	}
	var classes []string
	for class, res := range defectRe {
		for _, re := range res {
			if re.MatchString(clean) {
				classes = append(classes, class)
				break
			}
		}
	}
	sort.Strings(classes)
	if len(classes) > 0 {
		b.DefectClass = classes[0]
	}
	b.ContractRefs = reContractRef.MatchString(text)
	return b
}

func sectionInTarget(target string) bool {
	return reSection.MatchString(target) || reIDToken.MatchString(target) || strings.Contains(target, "M-0")
}

// H2Finding is one historical blocker-level finding and how the gates see it.
type H2Finding struct {
	Task, Scope, Milestone, Kind, ID string
	FirstRound                       int
	Source                           string // structured | freetext
	// Gate one: locatable means a file and line (code) or a section (plan)
	// could be extracted; strict reads the evidence text only, lenient also
	// pairs bare line numbers with the target file and counts task-packet
	// lines and section numbers in the target.
	Strict, Lenient string // locatable | undeterminable | no-evidence
	// Gate one as the rule is written: converge.CheckEvidence on the extracted
	// evidence. Historical findings carry no quote, so it can never pass.
	Gate1Now string
	// Gate two in three tiers through converge.CheckBasis with the task-level
	// IDs of spec.md: numbered ID only; plus a defect-class keyword proxy;
	// plus an unnumbered contract reference.
	Tier [3]bool
	// Gate two as written for code review: only packet criteria count, and
	// history has none.
	Gate2Now string
}

// H2Report is hypothesis 2.
type H2Report struct {
	Packets, Plans                      []H2Finding
	MinorFirst, FirstResolved, Advisory int
}

// ReplayH2 collects every blocker-level finding once (first appearance) and
// runs the gates.
func ReplayH2(tasks []*Task, ft Freetext) (*H2Report, error) {
	r := &H2Report{}
	for _, t := range tasks {
		for _, pid := range t.PacketIDs {
			p := t.State.Packets[pid]
			revs, _ := p.reviews()
			snaps, err := packetSnaps(t, pid, revs, ft)
			if err != nil {
				return nil, err
			}
			if len(snaps) == 0 {
				continue
			}
			seen := map[string]bool{}
			for i := 0; i <= firstPass(snaps); i++ {
				s := snaps[i]
				r.Advisory += len(s.Review.Advisory)
				fr, hasFT := ft[ftKey(t.Key, pid, s.N)]
				add := func(f H2Finding, evidence, target, fix, impact string) {
					f.Task, f.Scope, f.Milestone, f.Kind, f.FirstRound = t.Key, pid, p.Milestone, converge.KindCode, i+1
					evaluate(&f, t, evidence, target, fix, impact, "task-packet-"+pid+".md")
					r.Packets = append(r.Packets, f)
				}
				if !hasFT || fr.Supplement {
					for _, f := range s.Review.Findings {
						if seen[f.ID] {
							continue
						}
						seen[f.ID] = true
						switch {
						case f.Status != "open":
							r.FirstResolved++
						case !isBlocking(f.Severity):
							r.MinorFirst++
						default:
							add(H2Finding{ID: f.ID, Source: "structured"}, f.Evidence, f.targetString(), f.Fix, f.Impact)
						}
					}
				}
				for _, it := range fr.Items {
					if seen[it.ID] || it.Status != "open" {
						seen[it.ID] = true
						continue
					}
					seen[it.ID] = true
					text := ""
					if it.Reason != nil && *it.Reason < len(s.Review.Reasons) {
						text = s.Review.Reasons[*it.Reason]
					}
					add(H2Finding{ID: it.ID, Source: "freetext"}, text, "", "", "")
				}
			}
		}
		seen := map[string]bool{}
		round := map[string]int{}
		for _, pr := range t.State.Planning.Reviews {
			round[pr.Kind]++
			for _, f := range pr.Findings {
				key := pr.Kind + "/" + f.ID
				if seen[key] {
					continue
				}
				seen[key] = true
				if f.Status != "open" || !isBlocking(f.Severity) {
					continue
				}
				h := H2Finding{Task: t.Key, Scope: pr.Kind, Kind: converge.KindPlan, ID: f.ID, Source: "structured", FirstRound: round[pr.Kind]}
				evaluate(&h, t, f.Evidence, f.targetString(), f.Resolution, f.Impact, "")
				r.Plans = append(r.Plans, h)
			}
		}
	}
	return r, nil
}

func evaluate(f *H2Finding, t *Task, evidence, target, fix, impact, taskPacket string) {
	tf := targetFile(target)
	ev := classifyEvidence(evidence, tf, taskPacket)
	plan := f.Kind == converge.KindPlan
	switch {
	case strings.TrimSpace(evidence) == "":
		f.Strict = "no-evidence"
	case len(ev.FileLines) > 0 || (plan && len(ev.Sections) > 0):
		f.Strict = "locatable"
	default:
		f.Strict = "undeterminable"
	}
	f.Lenient = f.Strict
	if f.Strict == "undeterminable" && (len(ev.TargetLines) > 0 || len(ev.Sections) > 0 || (plan && sectionInTarget(target))) {
		f.Lenient = "locatable"
	}

	// Gate one as written: the extracted evidence, without the quote that
	// history never recorded.
	var cev []converge.Evidence
	for _, l := range ev.FileLines {
		cev = append(cev, converge.Evidence{Kind: converge.EvidenceFileLines, Path: l.Path, StartLine: l.Start, EndLine: l.End})
	}
	for _, s := range ev.Sections {
		cev = append(cev, converge.Evidence{Kind: converge.EvidenceArtifactSection, Section: s})
	}
	// No Repo: the historical candidates were not kept, and without a quote
	// the file-lines check fails before any file would be read.
	f.Gate1Now, _ = converge.CheckEvidence(converge.Finding{ID: f.ID, Evidence: cev}, &converge.AdmitContext{Kind: f.Kind, Plan: anySection{}})
	if f.Gate1Now == "" {
		f.Gate1Now = "passes"
	}

	bc := classifyBasis(strings.Join([]string{evidence, fix, target, impact}, "\n"), strings.Join([]string{evidence, fix, impact}, "\n"), t.SpecIDs)
	task := &converge.Contract{TaskIDs: sortedKeys(t.SpecIDs)}
	taskCtx := &converge.AdmitContext{Kind: f.Kind, Contract: task}
	first := ""
	if len(bc.Criteria) > 0 {
		first = bc.Criteria[0]
	}
	f.Tier[0] = converge.CheckBasis(converge.Basis{CriterionID: first}, taskCtx) == ""
	f.Tier[1] = f.Tier[0] || converge.CheckBasis(converge.Basis{DefectClass: bc.DefectClass, Mechanism: evidence}, taskCtx) == ""
	ref := &converge.Contract{TaskIDs: append(sortedKeys(t.SpecIDs), "#unnumbered-contract-ref")}
	f.Tier[2] = f.Tier[1] || (bc.ContractRefs && converge.CheckBasis(converge.Basis{CriterionID: "#unnumbered-contract-ref"}, &converge.AdmitContext{Kind: f.Kind, Contract: ref}) == "")

	// Gate two as written: a code review cites its packet's own criteria.
	scope := ""
	if !plan {
		scope = f.Scope
	}
	now := &converge.AdmitContext{Kind: f.Kind, Scope: scope, Contract: &converge.Contract{TaskIDs: task.TaskIDs, Packets: []converge.Packet{{ID: f.Scope}}}}
	f.Gate2Now = converge.CheckBasis(converge.Basis{CriterionID: first, DefectClass: bc.DefectClass, Mechanism: evidence}, now)
	if f.Gate2Now == "" {
		f.Gate2Now = "passes"
	}
}

// anySection: a section number counts as present (history keeps no artifact
// to check against).
type anySection struct{}

func (anySection) HasSection(string) bool                     { return true }
func (anySection) SectionText(string) (string, bool)          { return "", false }
func (anySection) Coverage(string) ([]string, []string, bool) { return nil, nil, false }
func (anySection) Split() converge.Split                      { return converge.Split{} }
