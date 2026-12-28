package main

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/task"
)

func TestAdjacentTranscriptLinesKeepTheirOwnOffsets(t *testing.T) {
	j := newJudge(t)
	task.Config.Dev = task.Client{Door: "claude", Native: true}
	path := task.Dir + "history"
	idle := `{"type":"progress","data":"` + strings.Repeat("p", 8192) + `"}` + "\n"
	usage := `{"type":"assistant","message":{"usage":{"input_tokens":17}}}` + "\n"
	body := idle + idle + usage + usage + idle + idle
	task.Put(path, []byte(body), 0600)
	got, cur, changed, exists, _, more := j.scanChat(path, task.Cursor{}, -1, false)
	if changed || !exists || more || len(got) != 2 || cur.Line != 6 || cur.Offset != int64(len(body)) || cur.Digest != fmt.Sprintf("%x", sha256.Sum256([]byte(body))) {
		t.Fatalf("line count, bytes or readings lost: %+v %+v", cur, got)
	}
	for i, g := range got {
		offset := 2*len(idle) + i*len(usage)
		if g.Kind != "meter" || g.Sample == nil || g.Sample.Tokens == nil || g.Sample.Tokens.Input == nil || *g.Sample.Tokens.Input != 17 ||
			g.Pos.Line != 2+i || g.Pos.Offset != int64(offset) || g.after.Line != 3+i ||
			g.after.Digest != fmt.Sprintf("%x", sha256.Sum256([]byte(body[:offset+len(usage)]))) {
			t.Fatalf("reading %d did not retain its position and prefix: %+v", i, g)
		}
	}
	// A one-byte difference in the next row must never share an earlier result.
	task.Put(path, []byte(idle+idle+idle[:len(idle)-2]+"!\n"), 0600)
	if err := task.Try(func() { j.scanChat(path, task.Cursor{}, -1, false) }); err == nil || !strings.Contains(err.Error(), "第 3 行") {
		t.Fatal("damaged third line", err)
	}
}

func TestIdenticalTurnRecordsAreStillEvents(t *testing.T) {
	j := newJudge(t)
	task.Config.Dev = task.Client{}
	path := task.Dir + "history"
	row := `{"type":"start","turn":"1"}` + "\n"
	end := `{"type":"end","turn":"1"}` + "\n"
	task.Put(path, []byte(row+row+end+end), 0600)
	got, cur, _, _, _, _ := j.scanChat(path, task.Cursor{}, -1, false)
	if len(got) != 4 || cur.Line != 4 || cur.NativeTurn != "" {
		t.Fatalf("turn records lost: %+v %+v", got, cur)
	}
	for i, want := range []string{"start", "start", "end", "end"} {
		if got[i].Kind != want || got[i].Pos.Line != i || got[i].Turn != "1" {
			t.Fatalf("event %d = %+v", i, got[i])
		}
	}
}
