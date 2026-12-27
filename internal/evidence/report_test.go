package evidence

import (
	"math"
	"testing"
)

func TestTerminalVerdicts(t *testing.T) {
	out := OutputTests("=== RUN   TestName\n--- PASS: TestNameTwo (0.10s)\n--- SKIP: TestName (0.00s)\n    --- FAIL: TestBad/case (1.59s)\nPASS\nok 1 - first # SKIP no feature\nok 2 - some name # TODO\nnot ok 3 - bad\nok 4 - good case\r\nok 5 - duplicate\nok 6 - duplicate\ntest_a (t.T.test_a) ... ok\ntest_b (t.T.test_b) ... skipped 'no'\ntest_c (t.T.test_c) ... ERROR\n=== RUN   test_d\n")
	for name, want := range map[string]Outcome{"TestName": Skipped, "TestNameTwo": Pass, "TestBad/case": Failed, "first": Skipped, "some name": Skipped, "bad": Failed, "good case": Pass, "duplicate": Ambiguous, "test_a": Pass, "test_b": Skipped, "test_c": Ambiguous, "test_d": ""} {
		if out[name].Outcome != want {
			t.Errorf("%q got %q, want %q", name, out[name].Outcome, want)
		}
	}
}
func TestReport(t *testing.T) {
	for _, s := range []string{`<testsuite/>`, `<testsuite><testcase name="x"/>`, `<testsuite><testcase name="x"/></testsuite><testsuite/>`, `<testsuites><testcase name="x"/></testsuites>`} {
		if _, e := JUnit([]byte(s)); e == nil {
			t.Errorf("accepted %s", s)
		}
	}
	ts, e := JUnit([]byte(`<?xml version="1.0"?><testsuites><testsuite><properties/><testcase name="a" file="f"/><testcase name="b"><skipped/></testcase><testcase name="c" status="disabled"/><testcase name="d"><error/></testcase><testcase name="e"><failure message="no match"/></testcase><testcase name="f"/><testcase name="f"/></testsuite></testsuites>`))
	if e != nil || ts["a"].Outcome != Pass || ts["a"].File != "f" || ts["b"].Outcome != Skipped || ts["c"].Outcome != Skipped || ts["d"].Outcome != Ambiguous || ts["e"].Outcome != Failed || ts["f"].Outcome != Ambiguous {
		t.Fatal(ts, e)
	}
}
func TestMetricFormat(t *testing.T) {
	for _, s := range []string{"FW_METRIC=NaN", "FW_METRIC=+Inf", "FW_METRIC=1\nFW_METRIC=2", "metric: 12"} {
		if _, e := number(s); e == nil {
			t.Fatal(s)
		}
	}
	if v, e := number("ok\nFW_METRIC=1.23\n"); e != nil || math.Abs(v-1.23) > 0.00001 {
		t.Fatal(v, e)
	}
}
