package main

import (
	"crypto/sha256"
	"encoding/gob"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 这是工具，不是测试：平时跳过，比出不同也不算不过，要人看。信箱的判断和话，把每一种局面全配一遍（连配不出来的也算），和改之前的那一版比。
// 动 Verdict 或者出话那一处以前，先在旧的那一版里跑 FW_MAIL_DUMP=旧.gob，改完再跑 FW_MAIL_BASE=旧.gob：
// 倒出来的是“哪种局面，原来说什么，现在说什么，有几处”，逐条看是不是有意的。
type mailDump struct {
	Code string // 判断和出话那两个文件的摘要：拿同一版和自己比，一定没有不同，不算比过
	Said []string
	At   []uint32
}

func everyMail(f func(proc.MailEvidence)) {
	b := []bool{false, true}
	for _, op := range mailOps {
		for _, client := range mailClients {
			for _, box := range []string{"没有信箱", "空的", "有信", "坏的", "读不出", "本号", "别号"} {
				for _, place := range []string{"", "本处", "异处"} {
					for _, there := range []string{"", "在", "合并", "停完", "没了", "换号", "空了", "查不清", "链接"} {
						for _, home := range []string{"", "还在", "没有", "查不清"} {
							for _, me := range []string{"在干", "合并", "停完", "编号坏了"} {
								for n := range 8 {
									for _, issue := range []string{"", "内容不对", "系统不让"} {
										for _, failed := range b {
											m := proc.MailEvidence{ID: "9-别人", Path: "/h9/tasks/T9", Issue: issue, Retry: issue == "系统不让",
												MailScene: proc.MailScene{Op: op, Client: client, Box: box, Place: place, There: there, Home: home, Me: me, Stray: n&1 > 0, Moved: n&2 > 0, Busy: n&4 > 0}}
											if client == "活着" {
												m.ClientIssue = " dev 客户端进程 77 还在向 /h9 报信。"
											}
											if v := reflect.ValueOf(&m).Elem().FieldByName("Failed"); v.IsValid() && v.Kind() == reflect.Bool {
												v.SetBool(failed) // 飞轮自己那一步没做成
											}
											f(m)
										}
									}
								}
							}
						}
					}
				}
			}
		}
	}
}

func TestToolMailAgainstBefore(t *testing.T) {
	dump, base := os.Getenv("FW_MAIL_DUMP"), os.Getenv("FW_MAIL_BASE")
	if dump == "" && base == "" {
		t.Skip("这是工具，不是测试。要用：FW_MAIL_DUMP 倒出底稿，FW_MAIL_BASE 和底稿比")
	}
	task.ID, task.Home, task.Config.Tree = "T1", "/h", "/树"
	var now, old mailDump
	sum := sha256.New()
	for _, file := range []string{"mailbox.go", "../../internal/proc/mailbox.go"} {
		b, err := os.ReadFile(file)
		task.Must(err)
		sum.Write(b)
	}
	now.Code = fmt.Sprintf("%x", sum.Sum(nil))
	seen := map[string]uint32{}
	everyMail(func(m proc.MailEvidence) {
		v := m.Verdict()
		s := v + "｜" + mailReason(m, v)
		n, ok := seen[s]
		if !ok {
			n = uint32(len(now.Said))
			seen[s], now.Said = n, append(now.Said, s)
		}
		now.At = append(now.At, n)
	})
	t.Logf("局面 %d，不同的话 %d", len(now.At), len(now.Said))
	if dump != "" {
		f, err := os.Create(dump)
		task.Must(err)
		task.Must(gob.NewEncoder(f).Encode(now))
		task.Must(f.Close())
		return
	}
	f, err := os.Open(base)
	task.Must(err)
	defer f.Close()
	task.Must(gob.NewDecoder(f).Decode(&old))
	if old.Code == now.Code {
		t.Fatal("底稿就是现在这一版倒出来的，没有东西可比")
	}
	if len(old.At) != len(now.At) {
		t.Fatalf("两版摆的局面不一样多：%d、%d", len(old.At), len(now.At))
	}
	moved := map[[6]string]int{}                                     // 结论变了的格子：动作、来者、信箱、那一件、原来、现在
	count, eg := map[[2]string]int{}, map[[2]string]proc.MailScene{} // 局面有几百万种，不存，只记每一种不同的头一个例子
	total, i := 0, 0
	everyMail(func(m proc.MailEvidence) {
		if k := [2]string{old.Said[old.At[i]], now.Said[now.At[i]]}; k[0] != k[1] {
			if total++; count[k] == 0 {
				eg[k] = m.MailScene
			}
			count[k]++
			was, _, _ := strings.Cut(k[0], "｜")
			if v := m.Verdict(); v != was {
				moved[[6]string{m.Op, m.Me, m.Box, m.There, was, v}]++
			}
		}
		i++
	})
	keys := make([][2]string, 0, len(count))
	for k := range count {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return count[keys[i]] > count[keys[j]] })
	t.Logf("结论变了的格子 %d 种", len(moved))
	for k, n := range moved {
		t.Logf("  按 %s，来者%s，信箱%s，那一件%q：%s → %s（%d 处）", k[0], k[1], k[2], k[3], k[4], k[5], n)
	}
	t.Logf("不同的局面 %d，分成 %d 种", total, len(keys))
	for _, k := range keys {
		t.Logf("%d 处，例如 %+v\n  原来：%s\n  现在：%s", count[k], eg[k], k[0], k[1])
	}
}
