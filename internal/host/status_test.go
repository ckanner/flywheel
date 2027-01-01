package host

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestOneStatusPerTask(t *testing.T) {
	v := ProgramStatus("blocked", "permission", "合并\n这版\x1b]7501;state=done\x07", 98)
	want := "\x1b]7501;state=blocked:app=fw:kind=permission:progress=98:msg=" + base64.StdEncoding.EncodeToString([]byte("合并 这版 ]7501;state=done")) + "\x1b\\"
	if v != want {
		t.Fatalf("%q", v)
	}
	v = ProgramStatus("done", "question", "状态", 88)
	if strings.Contains(v, "kind=") || strings.Contains(v, "progress=") || ProgramStatus("bleep", "foo", "bad", 0) != "" {
		t.Fatal(v)
	}
	v = ProgramStatus("working", "", "hello", 101)
	if strings.Contains(v, "progress=") {
		t.Fatal(v)
	}
}
