package main

import "testing"

func TestBadResult(t *testing.T) {
	if (result{}).valid("check") || !(result{Fails: []issue{}}).valid("check") || (result{Open: []issue{{ID: "x"}}}).valid("review") {
		t.Fatal("结果校验有误")
	}
}
