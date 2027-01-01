package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/ckanner/flywheel/internal/sre"
	"github.com/ckanner/flywheel/internal/task"
)

func TestAlertSwitchWithoutPlugins(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FW_HOME", home)
	t.Setenv("MECLAW_ONCALL_STATE_DIR", filepath.Join(home, "oncall"))
	check := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	check(os.WriteFile(filepath.Join(home, "channels.json"), []byte(`{"alerts":{"repo":"/missing","exclusive":true,"return":true}}`), 0600))
	check(os.WriteFile(filepath.Join(home, "sre.json"), []byte("invalid"), 0600))
	check(alertsEntry(nil))
	check(alertsEntry([]string{"status"}))
	if alertsEntry([]string{"on", "extra"}) == nil || alertsEntry([]string{"yes"}) == nil {
		t.Fatal("accepted extra arguments")
	}
	check(listen([]string{"--check"}))
	check(listen([]string{"--status"}))
	if e := listen([]string{"--start"}); !errors.Is(e, sre.ErrDisabled) {
		t.Fatal(e)
	}
	if e := startConversation("T1", home, []string{"--kind", "investigate", "--fault", "--request", "test"}); !errors.Is(e, sre.ErrDisabled) {
		t.Fatal(e)
	}
	if _, e := os.Stat(filepath.Join(home, "inbound")); !os.IsNotExist(e) {
		t.Fatal("created listener state")
	}
	check(alertsEntry([]string{"on"}))
	if _, e := sre.Require(home); e != nil {
		t.Fatal(e)
	}
	if e := listen([]string{"--check"}); e == nil {
		t.Fatal("ignored invalid alert project")
	}
	check(alertsEntry([]string{"off"}))
	check(listen(nil))
	if _, e := sre.Require(home); !errors.Is(e, sre.ErrDisabled) {
		t.Fatal(e)
	}
}

func TestAlertSwitchProtectsExistingInvestigation(t *testing.T) {
	j := newJudge(t)
	task.Config.Inquiry = &task.Inquiry{Study: &task.Study{Fault: true}}
	j.Study = &task.Investigation{Phase: task.Interrupted, Investigator: "first", Snapshot: "original"}
	key := studyKey(j.Study)
	retry := task.Message{Op: "retry-study", Args: []string{key, "resume"}}
	for _, m := range []task.Message{retry, {Op: "follow", Args: []string{"context"}}, {Op: "study-input", Args: []string{"ref"}}} {
		if next, err := j.studyControl(m); next != nil || !errors.Is(err, sre.ErrDisabled) || studyKey(j.Study) != key {
			t.Fatal(m, next, err)
		}
	}
	checkResume := func() {
		t.Helper()
		v, err := j.studyControl(retry)
		if err != nil || v.Phase != task.Explore || v.Investigator != "first" || v.Snapshot != "original" {
			t.Fatal(v, err)
		}
	}
	if err := sre.SetEnabled(task.Home, true); err != nil {
		t.Fatal(err)
	}
	checkResume()
	if err := sre.SetEnabled(task.Home, false); err != nil {
		t.Fatal(err)
	}
	task.Config.Inquiry.Study.Fault = false
	checkResume()
}
