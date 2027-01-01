package flow

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/exercise"
	"github.com/ckanner/flywheel/internal/seat"
	"github.com/ckanner/flywheel/internal/task"
)

func operationFixture(t *testing.T) (Order, Job) {
	t.Helper()
	o, j := fixture(t)
	o.Raw += "- A3 [操作] 命令行把负数变成 1 （R1）\n  - A3.1 输入 -5 看到 result=1\n"
	// Invoke the interpreter directly. The macOS /usr/bin shim writes
	// xcrun cache warnings into the very stream we must compare exactly.
	out, err := exec.CommandContext(t.Context(), "/usr/bin/xcrun", "--find", "python3").Output()
	check(t, err)
	python := strings.TrimSpace(string(out))
	if !filepath.IsAbs(python) || strings.ContainsAny(python, "'\r\n") {
		t.Fatal("missing Python interpreter")
	}
	o.Project.App = agreement.Application{Mode: "cli", Isolated: true, Start: "'" + python + `' -B -c 'import sys,clamp;print("result="+str(clamp.limit(int(sys.argv[1]))))'`}
	p, err := agreement.Parse(o.Raw)
	check(t, err)
	draft, err := measure(t.Context(), j.Home, j.User, o, p, o.Root)
	check(t, err)
	o = draft.Order
	_, err = Seal(j.Home, o)
	check(t, err)
	j.Spec, err = o.Spec()
	check(t, err)
	j.Order = j.Spec.Order
	put(t, o.Tree, ".fw/task.md", o.Raw)
	put(t, o.Tree, "clamp.py", good+"\n")
	loadCandidate(t, &j, 1, "check")
	if got := do(t, j); len(got.Failures()) > 0 {
		t.Fatal(got.Failures())
	}
	loadCandidate(t, &j, 1, "review")
	return o, j
}

func TestOperationsNeedIndependentStepEvidence(t *testing.T) {
	o, j := operationFixture(t)
	n := map[string]int{}
	answer := func(role string, v any) seat.Reply {
		r := respond(v)
		r.Session = role + "-thread"
		return r
	}
	j.ask = func(_ context.Context, q seat.Request, schema []byte) (seat.Reply, error) {
		n[q.Role]++
		if n[q.Role] == 1 && q.Session != "" || n[q.Role] > 1 && q.Session != q.Role+"-thread" {
			t.Fatal("crossed thread", q.Role, q.Session)
		}
		if q.Role == "review" {
			a := cleanAnswer()
			a.Matrix = append(a.Matrix, Verdict{"A3", "待实测", "命令行"})
			return answer(q.Role, a), nil
		}
		if _, err := os.Lstat(q.Tree + "/clamp.py"); !os.IsNotExist(err) {
			t.Fatal("code in evidence reader")
		}
		if _, err := os.Stat(q.Tree + "/.fw/input.json"); err != nil {
			t.Fatal(err)
		}
		switch q.Role {
		case "operate":
			b, err := os.ReadFile(q.Tree + "/.fw/input.json")
			if err != nil || !strings.Contains(q.Prompt, string(b)) || !strings.Contains(q.Prompt, "A3.1") || strings.Contains(q.Prompt, ".fw/input.json") {
				t.Fatal("operator needs the approved steps without a shell", err)
			}
			var input struct{ FixedStart string }
			if err := json.Unmarshal(b, &input); err != nil || input.FixedStart != o.Project.App.Start {
				t.Fatal("operator cannot distinguish the fixed argv prefix", err)
			}
			if q.Client.Door != "codex" {
				t.Fatal(q.Client)
			}
			s := exercise.Script{Moves: []exercise.Move{{ID: "A3.1", Args: []string{"-5"}}}}
			if n[q.Role] == 1 {
				s.Moves[0].ID = "A9.1"
			}
			return answer(q.Role, s), nil
		case "verdict":
			if q.Client.Door != "agy" {
				t.Fatal(q.Client)
			}
			got, err := os.ReadFile(q.Tree + "/.fw/proof/A3.1.txt")
			if err != nil || string(got) != "result=1\n" {
				t.Fatal(string(got), err)
			}
			v := exercise.Verdict{Marks: []exercise.Mark{{ID: "A3.1", Conclusion: "通过", Quote: "result=1", Why: "负数的结果是一"}}}
			if n[q.Role] == 1 {
				v.Marks[0].Quote = "invented"
			}
			return answer(q.Role, v), nil
		default:
			t.Fatal(q.Role)
		}
		return seat.Reply{}, nil
	}
	r := do(t, j)
	if len(r.Failures()) != 0 || r.Trial == nil || n["operate"] != 2 || n["verdict"] != 2 || len(r.Calls) != 5 {
		t.Fatal(r.Failures(), n)
	}
	check(t, r.CheckOperations(o, j.Spec, j.Input))
	check(t, j.DeliveryProof(j.Dir, j.Key[2]))
	continued := run{Job: j, order: o, prior: r}
	if session := continued.request(j.Source).Session; session != "review-thread" {
		t.Fatal("review lost", session)
	}
	missing := r
	missing.Trial = nil
	if missing.CheckOperations(o, j.Spec, j.Input) == nil {
		t.Fatal("missing trial accepted")
	}
	wrong := r
	wrong.Calls = slices.Clone(r.Calls)
	wrong.Calls[1].Session = "review-thread"
	if wrong.CheckOperations(o, j.Spec, j.Input) == nil {
		t.Fatal("operator saw code review")
	}
	fake := *r.Trial
	fake.Steps = slices.Clone(fake.Steps)
	fake.Steps[0].Do = "替代操作"
	wrong = r
	wrong.Trial = &fake
	if wrong.CheckOperations(o, j.Spec, j.Input) == nil {
		t.Fatal("steps changed")
	}
	r.Trial.Marks[0].Conclusion = "未过"
	if accepted(r, j.Key[2]) || len(r.Failures()) != 1 || !strings.Contains(r.Failures()[0].Text, "result=1") {
		t.Fatal("failed operation accepted")
	}
	path := filepath.Join(j.Out, "proof", "A3.1.txt")
	check(t, os.WriteFile(path, []byte("replaced"), 0600))
	if j.DeliveryProof(j.Dir, j.Key[2]) == nil {
		t.Fatal("evidence changed after adoption")
	}
}

func TestOperationsCannotBorrowAnotherAuthor(t *testing.T) {
	p, e := agreement.Parse(contract + "- A3 [操作] 调用命令看到一 （R1）\n")
	check(t, e)
	cfg := seat.Config{}
	c := cfg.Select("claude", "m", "high")
	g := cfg.Select("agy", "g", "high")
	b := cfg.Select("codex", "p", "high")
	o := Order{Raw: p.Raw, Developer: c}
	o.Project.App = agreement.Application{Mode: "cli", Start: "true", Isolated: true}
	check(t, o.freezeExaminers(t.TempDir()))
	spec := task.Spec{Dev: c}
	seen, reader, e := o.examination(p, spec, 1, strings.Repeat("c", 40))
	if e != nil || reader.Door != "agy" || !seen.Independent() {
		t.Fatal(reader, e)
	}
	spec.Team = &task.Team{Code: &task.Pair{Writer: g, Reviewer: b, Authors: []string{"claude", "agy"}}}
	if _, _, e = o.examination(p, spec, 1, ""); e == nil {
		t.Fatal("one of two writers read proof")
	}
	o.Developer = b
	spec = task.Spec{Dev: b}
	_, reader, e = o.examination(p, spec, 1, "")
	if e != nil || reader.Door != "claude" {
		t.Fatal(reader, e)
	}
	o.Project.App.Isolated = false
	if _, _, e = o.examination(p, spec, 1, ""); e == nil {
		t.Fatal("unisolated app")
	}
}

func TestWholeOperationsHaveTheirOwnClient(t *testing.T) {
	o := Order{Raw: strings.Replace(splitContract(), "## 分段", "- A4 [操作] 在命令行核对两个改动 （R1、R2）\n  - A4.1 传入零看到一\n## 分段", 1)}
	p, e := agreement.Parse(o.Raw)
	check(t, e)
	home := t.TempDir()
	check(t, o.freezeExaminers(home))
	check(t, o.checkExaminers(p))
	x := o.Examiners
	for _, v := range []struct {
		part  int
		model string
	}{{1, "gpt-6.2-sol"}, {2, "gpt-6.2-sol"}, {3, "gpt-6.3-astra"}} {
		if c := x.operator(p, v.part); c.Model != v.model || c.Effort != "high" || c.Door != "codex" {
			t.Fatal(v, c)
		}
	}
	x.Whole.Effort = "low"
	if o.checkExaminers(p) == nil {
		t.Fatal("unexpected effort")
	}
	x.Whole = nil
	if o.checkExaminers(p) == nil || x.operator(p, 3).Door != "" {
		t.Fatal("fell back to the segment operator")
	}
}

func TestCommandLineInputsExposeOnlyFrozenPeerAliases(t *testing.T) {
	var o Order
	o.Project.App.Start = "tool --module .fw/peers/core/util.py"
	o.Peers = []Peer{{Alias: "core", Root: "/private/source", Target: "private-target", Tree: "private-tree"}}
	for _, mode := range []string{"cli", "http"} {
		v := o.programInput(&exercise.Report{Mode: mode})
		if mode == "cli" {
			paths, ok := v["readOnlyPeers"].([]string)
			if !ok || !slices.Equal(paths, []string{".fw/peers/core/"}) || v["fixedStart"] != o.Project.App.Start {
				t.Fatal(v)
			}
		} else if v["readOnlyPeers"] != nil || v["fixedStart"] != nil {
			t.Fatal(v)
		}
		if strings.Contains(string(task.JSON(v)), "private") {
			t.Fatal("leaked external tree metadata")
		}
	}
	o.Peers = nil
	if v := o.programInput(&exercise.Report{Mode: "cli"}); v["readOnlyPeers"] != nil {
		t.Fatal(v)
	}
}
