// Package replay replays recorded review histories through internal/converge:
// hypothesis 3 on two historical task ledgers, hypothesis 2 on their findings,
// constructed non-converging sequences, and trial C / C2 records. It never
// calls a model; every rule decision is made by package converge.
package replay

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/ckanner/flywheel/internal/converge"
)

// histFinding is a finding as a historical state.json recorded it.
type histFinding struct {
	ID         string `json:"id"`
	Severity   string `json:"severity"`
	Status     string `json:"status"`
	Target     any    `json:"target"`
	Evidence   string `json:"evidence"`
	Fix        string `json:"fix"`
	Resolution string `json:"resolution"`
	Impact     string `json:"impact"`
}

func (f histFinding) targetString() string {
	switch t := f.Target.(type) {
	case string:
		return t
	case nil:
		return ""
	}
	b, _ := json.Marshal(f.Target)
	return string(b)
}

type histReview struct {
	At       string            `json:"at"`
	Verdict  string            `json:"verdict"`
	Findings []histFinding     `json:"findings"`
	Reasons  []string          `json:"reasons"`
	Advisory []json.RawMessage `json:"advisory"`
}

type histEvidence struct {
	Executor *struct {
		ChangedFiles []string `json:"changed-files"`
	} `json:"executor"`
	Review *histReview `json:"review"`
}

type histPacket struct {
	Milestone       string `json:"milestone"`
	EvidenceHistory []struct {
		Evidence histEvidence `json:"evidence"`
	} `json:"evidence-history"`
	Evidence histEvidence `json:"evidence"`
}

type planReview struct {
	Kind     string                 `json:"kind"`
	Verdict  string                 `json:"verdict"`
	Target   struct{ Revision int } `json:"target"`
	Findings []histFinding          `json:"findings"`
}

type stateFile struct {
	Status   string                `json:"status"`
	Packets  map[string]histPacket `json:"packets"`
	Planning struct {
		Reviews []planReview `json:"reviews"`
	} `json:"planning"`
}

// Task is one historical task ledger directory (state.json and spec.md).
type Task struct {
	Key, Name, Dir string
	State          stateFile
	SpecIDs        map[string]bool // numbered IDs defined in spec.md
	PacketIDs      []string
}

// LoadTask reads a task directory. It only reads.
func LoadTask(key, name, dir string) (*Task, error) {
	b, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		return nil, err
	}
	t := &Task{Key: key, Name: name, Dir: dir}
	if err := json.Unmarshal(b, &t.State); err != nil {
		return nil, fmt.Errorf("%s: %w", dir, err)
	}
	for id := range t.State.Packets {
		t.PacketIDs = append(t.PacketIDs, id)
	}
	sort.Strings(t.PacketIDs)
	spec, err := os.ReadFile(filepath.Join(dir, "spec.md"))
	if err != nil {
		return nil, err
	}
	t.SpecIDs = specIDs(string(spec))
	return t, nil
}

var (
	reSpecRow  = regexp.MustCompile(`(?m)^\|\s*((?:R|SJ|UX)-?\d+)\s*\|`)
	reSpecGate = regexp.MustCompile(`\b(G\d+)（`)
	reSpecSJUX = regexp.MustCompile(`\b((?:SJ|UX)-\d+)\b`)
)

// specIDs: numbered requirement rows, gates G1…, journeys SJ-, UX-.
func specIDs(spec string) map[string]bool {
	m := map[string]bool{}
	for _, re := range []*regexp.Regexp{reSpecRow, reSpecGate, reSpecSJUX} {
		for _, x := range re.FindAllStringSubmatch(spec, -1) {
			m[x[1]] = true
		}
	}
	return m
}

// reviews returns a packet's reviews sorted by time, deduplicated, and the
// longest changed-files list seen (cumulative against the base).
func (p histPacket) reviews() ([]histReview, []string) {
	var out []histReview
	var changed []string
	seen := map[string]bool{}
	add := func(e histEvidence) {
		if e.Executor != nil && len(e.Executor.ChangedFiles) > len(changed) {
			changed = e.Executor.ChangedFiles
		}
		if e.Review == nil || e.Review.Verdict == "" || seen[e.Review.At] {
			return
		}
		seen[e.Review.At] = true
		out = append(out, *e.Review)
	}
	for _, h := range p.EvidenceHistory {
		add(h.Evidence)
	}
	add(p.Evidence)
	sort.SliceStable(out, func(i, j int) bool { return out[i].At < out[j].At })
	return out, changed
}

// ftItem / ftRound: the hand transcription of free-text review rounds
// (design/flywheel-2/replay/data/freetext-rounds.json).
type ftItem struct {
	ID          string `json:"id"`
	Status      string `json:"status"`
	Reason      *int   `json:"reason"`
	Inferred    bool   `json:"inferred"`
	Target      string `json:"target"`
	TargetBasis string `json:"target_basis"`
}

type ftRound struct {
	Task       string   `json:"task"`
	Packet     string   `json:"packet"`
	Round      int      `json:"round"`
	Verdict    string   `json:"verdict"`
	Supplement bool     `json:"supplement"`
	Items      []ftItem `json:"items"`
}

// Freetext maps "task/packet/round" to a transcribed round.
type Freetext map[string]ftRound

// LoadFreetext reads the transcription file.
func LoadFreetext(p string) (Freetext, error) {
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	var f struct {
		Rounds []ftRound `json:"rounds"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	m := Freetext{}
	for _, r := range f.Rounds {
		m[ftKey(r.Task, r.Packet, r.Round)] = r
	}
	return m, nil
}

func ftKey(task, packet string, round int) string {
	return fmt.Sprintf("%s/%s/%d", task, packet, round)
}

func isBlocking(sev string) bool { return sev == "blocker" || sev == "major" }

// snap is one historical review round: the status it reported per ID.
type snap struct {
	N        int
	Verdict  string
	Status   map[string]string // open | resolved | minor
	Inferred map[string]bool
	Target   map[string]converge.Target
	Review   histReview
}

func packetSnaps(t *Task, pid string, revs []histReview, ft Freetext) ([]snap, error) {
	var out []snap
	for i, r := range revs {
		s := snap{N: i + 1, Verdict: r.Verdict, Status: map[string]string{}, Inferred: map[string]bool{}, Target: map[string]converge.Target{}, Review: r}
		fr, hasFT := ft[ftKey(t.Key, pid, i+1)]
		if hasFT && fr.Verdict != r.Verdict {
			return nil, fmt.Errorf("freetext %s/%s r%d: verdict %s, state.json says %s", t.Key, pid, i+1, fr.Verdict, r.Verdict)
		}
		if !hasFT || fr.Supplement {
			for _, f := range r.Findings {
				switch {
				case isBlocking(f.Severity) && f.Status == "open":
					s.Status[f.ID] = "open"
				case f.Status == "open":
					s.Status[f.ID] = "minor"
				default:
					s.Status[f.ID] = "resolved"
				}
				s.Target[f.ID] = converge.Target{Kind: converge.TargetFile, Path: targetFile(f.targetString())}
			}
		}
		for _, it := range fr.Items {
			s.Status[it.ID] = it.Status
			s.Inferred[it.ID] = it.Inferred
			switch it.Target {
			case "contract-check":
				s.Target[it.ID] = converge.Target{Kind: converge.TargetContractCheck}
			case "code":
				s.Target[it.ID] = converge.Target{Kind: converge.TargetFile}
			default:
				return nil, fmt.Errorf("freetext %s/%s %s: no target", t.Key, pid, it.ID)
			}
		}
		out = append(out, s)
	}
	return out, nil
}

func firstPass(snaps []snap) int {
	for i, s := range snaps {
		if s.Verdict == "pass" {
			return i
		}
	}
	return len(snaps) - 1
}

// historyContract: the historical "acceptance checks in the contract" are the
// task packets (with their L1 assertions) and spec.md. History has no
// numbered packet criteria.
type historyContract struct{}

func (historyContract) HasCriterion(string, string, string) bool { return false }
func (historyContract) Exists(string) bool                       { return false }
func (historyContract) IsContractPath(p string) bool {
	return strings.HasPrefix(path.Base(p), "task-packet-") || p == "spec.md"
}
func (historyContract) Covers(string, string) (bool, bool) { return false, false }
func (historyContract) IsNonGoal(string) bool              { return false }

// LaneStep is one decision point of one lane.
type LaneStep struct {
	Label    string // historical round, e.g. r3
	Verdict  string // historical verdict of that round
	Round    converge.Round
	Decision converge.ProgressDecision
}

// Diag notes a gap in the historical record and how it was filled.
type Diag struct {
	Task, Scope string
	Round       int
	ID, Kind    string
}

// PacketReplay is one packet's replay.
type PacketReplay struct {
	Task, Packet, Milestone string
	Verdicts                []string
	FirstPass               int
	Lanes                   map[string][]LaneStep
	LaneOf                  map[string]string
}

// strictInferred: transcribed "resolved" states that were inferred from the
// text count as unreported (variant DC of the earlier replay).
func replayPacket(t *Task, pid string, ft Freetext, strictInferred bool, diags *[]Diag) (PacketReplay, error) {
	p := t.State.Packets[pid]
	revs, _ := p.reviews()
	pr := PacketReplay{Task: t.Key, Packet: pid, Milestone: p.Milestone, Lanes: map[string][]LaneStep{}, LaneOf: map[string]string{}}
	snaps, err := packetSnaps(t, pid, revs, ft)
	if err != nil {
		return pr, err
	}
	for _, s := range snaps {
		pr.Verdicts = append(pr.Verdicts, s.Verdict)
	}
	pr.FirstPass = firstPass(snaps)
	l := converge.NewLedger(converge.Scope{Artifact: pid, Milestone: p.Milestone}, converge.Options{Main: converge.KindCode, ExpectedRounds: 3, ChurnWindow: 3})
	for i := 0; i <= pr.FirstPass; i++ {
		s := snaps[i]
		status := func(id string) string {
			st := s.Status[id]
			if strictInferred && s.Inferred[id] && st == "resolved" {
				return ""
			}
			return st
		}
		var carried []converge.CarriedOutcome
		for _, e := range l.Open() {
			final := converge.StatusStillOpen
			switch status(e.ID) {
			case "resolved":
				final = converge.EntryClosed
			case "minor": // a blocker the reviewer downgraded: the rule's withdrawal
				final = converge.EntryWithdrawn
				appendDiag(diags, t, pid, s.N, e.ID, "minor-reclass", !strictInferred)
			case "":
				appendDiag(diags, t, pid, s.N, e.ID, "unreported", !strictInferred)
			}
			carried = append(carried, converge.CarriedOutcome{ID: e.ID, Final: final})
		}
		var news []converge.NewOutcome
		for _, id := range sortedKeys(s.Status) {
			if status(id) != "open" {
				continue
			}
			if e := l.Entry(id); e != nil && e.Status == converge.EntryOpen {
				continue
			}
			tg := s.Target[id]
			lane := converge.Route(tg, historyContract{}, converge.KindCode)
			if prev, ok := pr.LaneOf[id]; ok && prev != lane {
				return pr, fmt.Errorf("%s %s %s: routed to %s and %s", t.Key, pid, id, prev, lane)
			}
			pr.LaneOf[id] = lane
			e := l.Entry(id)
			// History has no per-round changed lines: every new blocker counts
			// as on just-changed code, the least favourable case for churn.
			news = append(news, converge.NewOutcome{Finding: converge.Finding{ID: id, Severity: converge.SeverityBlocker, Target: tg}, Lane: lane,
				Admission: converge.Admission{Admitted: true, OnChanged: true}, Recurred: e != nil && e.Status == converge.EntryClosed})
		}
		// The facts come from the ledger's own open entries and carry a lane,
		// so Commit cannot reject them.
		rounds, decisions, _ := l.Commit(carried, news, nil, fmt.Sprintf("r%d", s.N))
		for lane, r := range rounds {
			pr.Lanes[lane] = append(pr.Lanes[lane], LaneStep{Label: fmt.Sprintf("r%d", s.N), Verdict: s.Verdict, Round: r, Decision: decisions[lane]})
		}
	}
	return pr, nil
}

func appendDiag(diags *[]Diag, t *Task, pid string, n int, id, kind string, record bool) {
	if record && diags != nil {
		*diags = append(*diags, Diag{Task: t.Key, Scope: pid, Round: n, ID: id, Kind: kind})
	}
}

// Count returns how many decisions of a replay took action a.
func (pr PacketReplay) Count(a string) int {
	n := 0
	for _, steps := range pr.Lanes {
		for _, s := range steps {
			if s.Decision.Action == a {
				n++
			}
		}
	}
	return n
}

// PassLabel is the historical round in which every lane is clear: the last
// lane's pass. "" when a lane never passes.
func (pr PacketReplay) PassLabel() string {
	if len(pr.Lanes) == 0 {
		return fmt.Sprintf("r%d", 1)
	}
	last := 0
	for _, steps := range pr.Lanes {
		s := steps[len(steps)-1]
		if s.Decision.Action != converge.ActionPass {
			return ""
		}
		var n int
		fmt.Sscanf(s.Label, "r%d", &n)
		if n > last {
			last = n
		}
	}
	return fmt.Sprintf("r%d", last)
}

// OverExpected reports the main lane over the expected rounds at any point.
func (pr PacketReplay) OverExpected() bool {
	for _, s := range pr.Lanes[converge.KindCode] {
		if s.Decision.OverExpected {
			return true
		}
	}
	return false
}

// HistoryReport is hypothesis 3 on the two tasks.
type HistoryReport struct {
	Tasks    []*Task
	D, DC    []PacketReplay
	Diags    []Diag
	Plans    []PlanSegment
	RawCount int // reviews read
}

// ReplayHistory runs variant D (per-finding routing, transcription as
// written) and DC (inferred "resolved" counted as unreported).
func ReplayHistory(tasks []*Task, ft Freetext) (*HistoryReport, error) {
	h := &HistoryReport{Tasks: tasks}
	for _, t := range tasks {
		for _, pid := range t.PacketIDs {
			revs, _ := t.State.Packets[pid].reviews()
			if len(revs) == 0 {
				continue
			}
			h.RawCount += len(revs)
			for _, strict := range []bool{false, true} {
				r, err := replayPacket(t, pid, ft, strict, &h.Diags)
				if err != nil {
					return nil, err
				}
				if strict {
					h.DC = append(h.DC, r)
				} else {
					h.D = append(h.D, r)
				}
			}
		}
		h.Plans = append(h.Plans, replayPlans(t)...)
	}
	return h, nil
}

// PlanSegment is one stretch of plan reviews ending in a pass.
type PlanSegment struct {
	Task, Kind string
	Seg        int
	Steps      []LaneStep
}

// replayPlans cuts each kind of plan review into segments ending at a pass;
// each segment is its own scope (history has no milestone field).
func replayPlans(t *Task) []PlanSegment {
	var out []PlanSegment
	for _, kind := range []string{"design", "plan"} {
		var cur []planReview
		segN := 0
		flush := func() {
			if len(cur) == 0 {
				return
			}
			segN++
			seg := PlanSegment{Task: t.Key, Kind: kind, Seg: segN}
			l := converge.NewLedger(converge.Scope{Artifact: fmt.Sprintf("%s-%d", kind, seg.Seg)}, converge.Options{Main: converge.KindPlan, ExpectedRounds: 3, ChurnWindow: 3})
			for _, r := range cur {
				status := map[string]string{}
				for _, f := range r.Findings {
					switch {
					case isBlocking(f.Severity) && f.Status == "open":
						status[f.ID] = "open"
					case f.Status == "open":
						status[f.ID] = "minor"
					default:
						status[f.ID] = "resolved"
					}
				}
				var carried []converge.CarriedOutcome
				for _, e := range l.Open() {
					final := converge.StatusStillOpen
					switch status[e.ID] {
					case "resolved":
						final = converge.EntryClosed
					case "minor":
						final = converge.EntryWithdrawn
					}
					carried = append(carried, converge.CarriedOutcome{ID: e.ID, Final: final})
				}
				var news []converge.NewOutcome
				for _, id := range sortedKeys(status) {
					if status[id] != "open" {
						continue
					}
					e := l.Entry(id)
					if e != nil && e.Status == converge.EntryOpen {
						continue
					}
					news = append(news, converge.NewOutcome{Finding: converge.Finding{ID: id, Severity: converge.SeverityBlocker}, Lane: converge.KindPlan,
						Admission: converge.Admission{Admitted: true, OnChanged: true}, Recurred: e != nil && e.Status == converge.EntryClosed})
				}
				rounds, decisions, _ := l.Commit(carried, news, nil, fmt.Sprintf("v%d", r.Target.Revision))
				verdict := r.Verdict
				if verdict == "revise" {
					verdict = "return"
				}
				if rd, ok := rounds[converge.KindPlan]; ok {
					seg.Steps = append(seg.Steps, LaneStep{Label: fmt.Sprintf("v%d", r.Target.Revision), Verdict: verdict, Round: rd, Decision: decisions[converge.KindPlan]})
				}
			}
			out = append(out, seg)
			cur = nil
		}
		for _, r := range t.State.Planning.Reviews {
			if r.Kind != kind {
				continue
			}
			cur = append(cur, r)
			if r.Verdict == "pass" {
				flush()
			}
		}
		flush()
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
