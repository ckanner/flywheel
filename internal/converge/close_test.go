package converge

import (
	"reflect"
	"testing"
)

func twoHunks(first, second string) string {
	return "diff --git a/src/a.ts b/src/a.ts\n--- a/src/a.ts\n+++ b/src/a.ts\n" +
		"@@ -1 +1 @@\n-" + first + "\n+" + first + "x\n" +
		"diff --git a/src/b.ts b/src/b.ts\n--- a/src/b.ts\n+++ b/src/b.ts\n" +
		"@@ -1 +1 @@\n-" + second + "\n+" + second + "x\n"
}

func TestCloseMutationWholeThenEachHunk(t *testing.T) {
	cases := []struct {
		name     string
		patch    string
		status   string
		hunks    int
		uncaught []int
	}{
		{"single hunk caught", patch("src/a.ts", "caught"), CloseClosed, 0, nil},
		{"single hunk survives", patch("src/a.ts", "keep"), CloseStillOpen, 0, []int{0}},
		{"whole no longer applies", patch("src/a.ts", "noapply"), CloseReturnToReviewer, 0, nil},
		{"whole times out", patch("src/a.ts", "timeout"), CloseReturnToReviewer, 0, nil},
		{"every hunk caught", twoHunks("caught", "caught"), CloseClosed, 2, nil},
		// The whole patch is caught only because of hunk 1; hunk 2 alone
		// still passes, so the finding stays open and names hunk 2.
		{"one hunk survives alone", twoHunks("caught", "keep"), CloseStillOpen, 2, []int{2}},
		{"one hunk no longer applies", twoHunks("caught", "caught noapply"), CloseReturnToReviewer, 0, nil},
		{"one hunk times out", twoHunks("caught", "caught timeout"), CloseReturnToReviewer, 0, nil},
	}
	for _, tc := range cases {
		var calls []string
		c := baseCtx()
		c.RunMutation = mutRunner(&calls)
		r := CloseMutation(Mutation{Patch: tc.patch, Cmd: "npm test"}, c)
		if r.Status != tc.status || !reflect.DeepEqual(r.Uncaught, tc.uncaught) {
			t.Errorf("%s: %+v", tc.name, r)
		}
		if tc.hunks > 0 && len(r.Hunks) != tc.hunks {
			t.Errorf("%s: %d hunk results", tc.name, len(r.Hunks))
		}
	}
	// "one hunk no longer applies": the whole patch contains "noapply" too, so
	// it returns before any hunk runs; check the hunk path separately.
	c := baseCtx()
	c.RunMutation = func(m Mutation) MutationResult {
		if m.Patch == twoHunks("caught", "keep") {
			return MutationResult{Baseline: held, Applied: true, Ran: true}
		}
		return MutationResult{Baseline: held, Applied: len(SplitHunks(m.Patch)) == 1 && m.Patch != SplitHunks(twoHunks("caught", "keep"))[1], Ran: true}
	}
	r := CloseMutation(Mutation{Patch: twoHunks("caught", "keep"), Cmd: "npm test"}, c)
	if r.Status != CloseReturnToReviewer || len(r.Hunks) != 2 || r.Hunks[1].Applied {
		t.Errorf("hunk that does not apply alone: %+v", r)
	}
	// An invalid mutation is returned without running anything.
	calls := 0
	c.RunMutation = func(Mutation) MutationResult { calls++; return MutationResult{} }
	r = CloseMutation(Mutation{Patch: patch("tests/a.test.ts", "x"), Cmd: "npm test"}, c)
	if r.Status != CloseReturnToReviewer || r.Note == "" || calls != 0 {
		t.Errorf("invalid mutation: %+v calls=%d", r, calls)
	}
}
