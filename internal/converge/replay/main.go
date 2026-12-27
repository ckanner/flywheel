package replay

import (
	"flag"
	"fmt"
	"io"
	"strings"
	"time"
)

// Main is the converge-replay command. It reads recorded data only from the
// paths it is given, prints a Markdown report to stdout and returns the exit
// code: 0 done, 1 usage or runtime error, 3 a constructed sequence did not
// match the plan's expectation.
//
//	converge-replay history   -v1 DIR -v2 DIR -freetext FILE
//	converge-replay scenarios
//	converge-replay trials    -run DIR [-run DIR] -criteria DIR -reviews DIR -tmp DIR [-deps DIR] [-only ID,ID] [-check-timeout 10m]
func Main(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: converge-replay history|scenarios|trials [flags]")
		return 1
	}
	fs := flag.NewFlagSet("converge-replay "+args[0], flag.ContinueOnError)
	fs.SetOutput(stderr)
	switch args[0] {
	case "history":
		v1 := fs.String("v1", "", "first task ledger directory (state.json, spec.md)")
		v2 := fs.String("v2", "", "second task ledger directory")
		ftp := fs.String("freetext", "", "hand transcription of free-text review rounds (JSON)")
		if fs.Parse(args[1:]) != nil {
			return 1
		}
		if *v1 == "" || *v2 == "" || *ftp == "" {
			fmt.Fprintln(stderr, "history needs -v1, -v2 and -freetext")
			return 1
		}
		return runHistory(*v1, *v2, *ftp, stdout, stderr)
	case "scenarios":
		if fs.Parse(args[1:]) != nil {
			return 1
		}
		var rs []ScenarioResult
		bad := false
		for _, s := range scenarioList() {
			r := RunScenario(s)
			bad = bad || len(r.Mismatch) > 0
			rs = append(rs, r)
		}
		RenderScenarios(stdout, rs)
		if bad {
			return 3
		}
		return 0
	case "trials":
		var runs multi
		fs.Var(&runs, "run", "trial record directory (repeatable): experiments/c-run, experiments/c2-run")
		crit := fs.String("criteria", "", "packet criteria directory (experiments/criteria)")
		revs := fs.String("reviews", "", "experiment A review records (experiments/reviews)")
		tmp := fs.String("tmp", "", "scratch directory for clones; the work directories are only read")
		only := fs.String("only", "", "comma-separated product IDs")
		to := fs.Duration("check-timeout", 10*time.Minute, "timeout of one check run")
		deps := fs.String("deps", "", "dependencies installed once from the work directories' lock file (package-lock.json and node_modules), copied into each clone")
		if fs.Parse(args[1:]) != nil {
			return 1
		}
		if len(runs) == 0 || *crit == "" || *revs == "" || *tmp == "" {
			fmt.Fprintln(stderr, "trials needs -run, -criteria, -reviews and -tmp")
			return 1
		}
		cfg := TrialConfig{RunDirs: runs, CriteriaDir: *crit, ReviewsDir: *revs, Tmp: *tmp, CheckTimeout: *to, Deps: *deps}
		if *only != "" {
			cfg.Only = strings.Split(*only, ",")
		}
		ps, err := ReplayTrials(cfg)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		RenderTrials(stdout, ps)
		return 0
	}
	fmt.Fprintf(stderr, "unknown subcommand %q\n", args[0])
	return 1
}

func runHistory(v1, v2, ftp string, stdout, stderr io.Writer) int {
	t1, err := LoadTask("v1", "首版", v1)
	if err == nil {
		var t2 *Task
		if t2, err = LoadTask("v2", "第二版", v2); err == nil {
			var ft Freetext
			if ft, err = LoadFreetext(ftp); err == nil {
				var h *HistoryReport
				if h, err = ReplayHistory([]*Task{t1, t2}, ft); err == nil {
					var r *H2Report
					if r, err = ReplayH2([]*Task{t1, t2}, ft); err == nil {
						RenderHistory(stdout, h)
						RenderH2(stdout, r)
						return 0
					}
				}
			}
		}
	}
	fmt.Fprintln(stderr, err)
	return 1
}

// scenarioList is the set the scenarios subcommand runs; tests swap it.
var scenarioList = Scenarios

type multi []string

func (m *multi) String() string     { return strings.Join(*m, ",") }
func (m *multi) Set(v string) error { *m = append(*m, v); return nil }
