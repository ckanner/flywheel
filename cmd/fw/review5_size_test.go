package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/task"
)

// 原则八：现状和流水的大小。

// r8Said 是你看得见的话：现状里的、停下来那一句，和这一步报出来的错。
func r8Said(j *runner, err error) string {
	return fmt.Sprint(err, "\n", j.Problem, "\n", j.Warning, "\n", string(task.JSON(j.Held)))
}

// 现状写出来会超过读的上限：不写，留着上一份完整的，说得出是哪一项太大。没超的照写。
func TestStateTooBigKeepsLastWhole(t *testing.T) {
	path := func() string { return task.Dir + "state.json" }
	for _, c := range []struct {
		mib  int
		fits bool
	}{{12, true}, {17, false}} {
		t.Run(fmt.Sprintf("%d MiB", c.mib), func(t *testing.T) {
			j := s4Judge(t)
			v := j.snapshot()
			at := facts{Code: v.Code, Table: v.Table}
			j.record("step", at)
			done := at
			done.Receipt = j.Gate.Letter.ID
			j.record("step", done)
			at.Result = &result{Fails: []issue{}}
			j.record("check.result", at)
			before, err := os.ReadFile(path())
			task.Must(err)
			at.Result = &result{Open: []issue{{"意见1", strings.Repeat("a", c.mib<<20)}}} // 评审的说明只进 texts
			err = task.Try(func() { j.record("review.result", at) })
			after, e := os.ReadFile(path())
			task.Must(e)
			if c.fits {
				if err != nil || len(after) < c.mib<<20 {
					t.Fatalf("没超过上限，该照写：%v，写了 %d 字节", err, len(after))
				}
				return
			}
			if len(after) > 16<<20 {
				t.Errorf("现状写了 %d 字节，超过 16 MiB，谁也读不了", len(after))
			}
			if !bytes.Equal(after, before) || !json.Valid(after) {
				t.Errorf("没留着上一份完整的：原来 %d 字节，现在 %d 字节", len(before), len(after))
			}
			// 太大的是评审那一条的说明：说 texts、说“意见1”、说“正文”都行
			if said := r8Said(j, err); !strings.Contains(said, "state.json") || !regexp.MustCompile(`(?i)texts|意见1|正文|说明`).MatchString(said) {
				t.Errorf("没说 state.json 写不下、是哪一项太大：%.600s", said)
			}
		})
	}
}

// 现状里写着流水有多大；满 256 MiB 起提醒一句，不停，照样干。文件是撑大的，中间是空洞，不占盘。
func TestLogSizeIsShown(t *testing.T) {
	size := func(mib int) *regexp.Regexp { // 写字节数、写 MiB、写 MB 都行
		b := fmt.Sprint(mib << 20)
		return regexp.MustCompile(fmt.Sprintf(`\b%s[0-9]{%d}\b|\b%d(\.[0-9]+)? ?Mi?B?\b|\b(%s|%d)(\.[0-9]+)? ?MB\b`, b[:4], len(b)-4, mib, b[:3], (mib<<20+999999)/1000000))
	}
	j := t3Page(t)
	log := task.Dir + "events.jsonl"
	for _, mib := range []int{100, 200, 300} {
		if err := os.Truncate(log, int64(mib)<<20); err != nil {
			t.Fatal(err)
		}
		t3Ask(t, j, "pause") // 记一笔，现状跟着重写
		t3Ask(t, j, "resume")
		v5Looks(j, 3)
		b, err := os.ReadFile(task.Dir + "state.json")
		task.Must(err)
		if !size(mib).Match(b) {
			t.Errorf("流水有 %d MiB，现状里没写：%.600s", mib, b)
		}
		if warned := regexp.MustCompile(`events\.jsonl|流水`).MatchString(j.Warning + j.Problem); warned != (mib >= 256) {
			t.Errorf("流水 %d MiB，提醒了=%v：%q %q", mib, warned, j.Warning, j.Problem)
		}
		if len(j.Held) != 0 || j.Gate.Paused {
			t.Errorf("流水 %d MiB，停下来了：%s", mib, v5Show(j))
		}
	}
	if !t3Merge(j) {
		t.Errorf("流水大了，活干不下去了：%s", v5Show(j))
	}
}
