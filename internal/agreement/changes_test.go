package agreement

import (
	"slices"
	"testing"
)

func TestRevisionsAccountForEveryItem(t *testing.T) {
	page := func(r, a, text string) Page {
		return Page{
			Requirements: []Item{{r, "positive"}},
			Criteria:     []Criterion{{ID: a, Kind: Check, Text: "tests", Requirements: []string{r}, Cases: []Item{{a + ".1", text}}}},
		}
	}
	old, newPage := page("R1", "A1", "one"), page("R3", "A1", "two")
	old.Requirements = append(old.Requirements, Item{"R2", "negative"})
	diff := []Change{{"R1", Rename, "R3"}, {"R2", Delete, ""}, {"A1", Keep, "A1"}, {"A1.1", Rewrite, "A1.1"}}
	if e := ConfirmChanges(old, newPage, diff); e != nil {
		t.Fatal(e)
	}
	if e := ConfirmChanges(old, newPage, diff[1:]); e == nil {
		t.Fatal("missing requirement")
	}
	for _, bad := range []Change{{"R1", Keep, "R3"}, {"R1", Rewrite, "R3"}, {"R1", Rename, "A1"}, {"R1", "?", "R3"}, {"R2", Delete, "R2"}, {"R2", Rename, "R3"}, {"A1", Delete, ""}, {"A1", Rename, "A1"}, {"A1.1", Keep, "A1.1"}, {"A1.1", Rewrite, "R2"}} {
		d := slices.Clone(diff)
		for i, c := range d {
			if bad.From == c.From {
				d[i] = bad
			}
		}
		if e := ConfirmChanges(old, newPage, d); e == nil {
			t.Errorf("accepted %v", bad)
		}
	}
	diff[0] = diff[1]
	if e := ConfirmChanges(old, newPage, diff); e == nil {
		t.Fatal("duplicate")
	}
}
