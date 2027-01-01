package evidence

import "testing"

func TestRepeatNamesAndCompilationErrors(t *testing.T) {
	why := func(body string) string { return diagnosis(Measurement{Detail: body}, OutputTests(body)) }
	if why("--- FAIL: TestOld (0.12s)\nunknown") != why("warning\n--- FAIL: TestOld (0.22s)\n") || why("--- FAIL: TestOld (0.12s)") == why("--- FAIL: TestNew (0.12s)") {
		t.Fatal("unstable terminal test identity")
	}
	a := "2026-10-10T10:11:12.123Z build 4.33s at 0xffca0f: undefined: height"
	b := "2026-10-10T10:11:14.134Z build 8.22s at 0xffca00: undefined: height"
	if why(a) != why(b) || why(a) == why(b+"A") || why("got 5 want 7") == why("got 6 want 7") {
		t.Fatal(why(a), why(b))
	}
}
