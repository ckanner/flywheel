package e2e

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The long path excludes probes already covered by the short one. Both
// campaigns must therefore use the very same recording of the short path.
type killReference struct {
	Revision, Host, Door, Happened string
	Long                           bool
	Points                         [][5]string
}

func killFile(dir, door string, long bool) string {
	return filepath.Join(dir, fmt.Sprintf("%s-%t.json", door, long))
}
func (r *ref) export(t *testing.T, door string, long bool) {
	dir := os.Getenv("FW_KILL_EXPORT")
	if dir == "" {
		return
	}
	plan := killReference{Revision: os.Getenv("FW_KILL_REV"), Host: host(), Door: door, Long: long, Happened: r.happened}
	for _, p := range r.all {
		plan.Points = append(plan.Points, [5]string{p.role, p.inst, p.pid, p.name, p.place})
	}
	if plan.Revision == "" || plan.Happened == "" || len(plan.Points) == 0 {
		t.Fatal("中断计划不完整")
	}
	b, err := json.Marshal(plan)
	if err == nil {
		err = os.WriteFile(killFile(dir, door, long), b, 0600)
	}
	if err != nil {
		t.Fatal(err)
	}
}
func killBaseline(t *testing.T, door string, long bool) *ref {
	t.Helper()
	dir := os.Getenv("FW_KILL_IMPORT")
	if dir == "" {
		return reference(t, door, host(), long)
	}
	b, e := os.ReadFile(killFile(dir, door, long))
	if e != nil {
		t.Fatal(e)
	}
	var p killReference
	if err := json.Unmarshal(b, &p); err != nil {
		t.Fatal(err)
	}
	if p.Revision == "" || p.Revision != os.Getenv("FW_KILL_REV") || p.Host != host() || p.Door != door || p.Long != long || len(p.Points) == 0 || p.Happened == "" {
		t.Fatal("中断计划与本次运行不符")
	}
	r := &ref{happened: p.Happened}
	for _, f := range p.Points {
		if !instName.MatchString(f[1]) || f[2] == "" || f[3] == "" || f[4] == "" {
			t.Fatal("中断计划落点不完整")
		}
		r.all = append(r.all, point{f[0], f[1], f[2], f[3], f[4]})
	}
	notShrunk(t, door, long, r.all)
	return r
}

type partReport struct {
	Revision, Door, Plan                    string
	Long                                    bool
	Targets                                 []string
	Part, Parts, Total, Run, Missed, Spared int
}

func (r partReport) includes(i int) bool { return i%r.Parts == r.Part-1 }
func (r partReport) size() int           { return (r.Total + r.Parts - r.Part) / r.Parts }
func portion(raw string, total int) (partReport, error) {
	r := partReport{Part: 1, Parts: 1, Total: total}
	if raw != "" {
		if n, e := fmt.Sscanf(raw, "%d/%d", &r.Part, &r.Parts); n != 2 || e != nil || r.Part < 1 || r.Parts < 2 || r.Part > r.Parts || r.Parts > total || fmt.Sprintf("%d/%d", r.Part, r.Parts) != raw {
			return r, errors.New("中断计划分片编号无效")
		}
	}
	return r, nil
}
func batch(t *testing.T, door string, long bool, ref *ref, whole, step int) partReport {
	raw := os.Getenv("FW_KILL_PART")
	report, err := portion(raw, whole)
	if err != nil {
		t.Fatal(err)
	}
	if raw == "" {
		return report
	}
	if step != 1 || os.Getenv("FW_KILL_ALL") != "1" || os.Getenv("FW_KILL_IMPORT") == "" || os.Getenv("FW_KILL_REPORT") == "" {
		t.Fatal("分片必须使用同一份中断计划，逐个执行并出具报告")
	}
	report.Revision, report.Door, report.Long = os.Getenv("FW_KILL_REV"), door, long
	h := sha256.New()
	for _, p := range ref.all {
		fmt.Fprintf(h, "%s %s %s %s %s\n", p.role, p.inst, p.pid, p.name, p.place)
	}
	report.Plan = fmt.Sprintf("%x", h.Sum(nil))
	t.Logf("共 %d 项，分片 %s 应执行 %d 项", whole, raw, report.size())
	return report
}
func (r partReport) write(t *testing.T, targets []string, missed, spared int) {
	if r.Parts == 1 {
		return
	}
	run := len(targets)
	if run != r.size() || missed != 0 || t.Failed() {
		t.Errorf("分片 %d 缺失或失败，计划 %d 执行 %d 未命中 %d", r.Part, r.size(), run, missed)
		return
	}
	r.Run, r.Missed, r.Spared, r.Targets = run, missed, spared, targets
	b, e := json.Marshal(r)
	if e == nil {
		e = os.WriteFile(os.Getenv("FW_KILL_REPORT"), b, 0600)
	}
	if e != nil {
		t.Error(e)
	}
}
func TestKillPartsAccountForEveryTarget(t *testing.T) {
	for _, raw := range strings.Fields("0/3 4/3 -1/3 1/0 2/1 1/5000 1/3x x 3") {
		if _, e := portion(raw, 17); e == nil {
			t.Fatal("accepted invalid part", raw)
		}
	}
	for total := 3; total <= 3200; total += 7 {
		got := make([]int, total)
		for part := 1; part <= 3; part++ {
			p, e := portion(fmt.Sprintf("%d/3", part), total)
			if e != nil {
				t.Fatal(e)
			}
			count := 0
			for i := range total {
				if p.includes(i) {
					got[i]++
					count++
				}
			}
			if count != p.size() {
				t.Fatal(count, p)
			}
		}
		for i, v := range got {
			if v != 1 {
				t.Fatal(total, i, v)
			}
		}
	}
}
