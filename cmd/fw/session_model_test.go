package main

import (
	"context"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// 会话和请求归谁，规矩先在小模型（testdata/model.py）上跑通，再写程序。这里守着模型自己：五样检验各看一面，
// 不碰程序，也不看程序。真程序接上以后，用同一个 fuzz.py 再查一遍。
//
//	手排  hand.py   固定的场面，每一处写明该是什么
//	对拍  model.py  和生成器 outer.py 逐步比，两边各写各的
//	乱走  fuzz.py   一个随机的客户端自己记着真忙还是真闲，查有没有误放、有没有说不清来由的拦着
//	攒着办 fuzz.py split  同一串事攒成几批办和一条一条办，走到同一处
//	定好的 fuzz.py cases  随机走看不出来的几串，模型和真程序走同一份
//
// 平常每样跑几百串；FW_FUZZ 写串数，验收时两万。

var sessionChecks = []struct {
	Name string
	Args []string // 后面接：从第几个种子、几串、设置
	Runs string
	Tail []string
}{
	{"手排", []string{"hand.py"}, "", nil},
	{"定好的几串", []string{"fuzz.py"}, "1", []string{"cases"}},
	{"对拍", []string{"model.py"}, "300", nil},
	{"攒着办", []string{"fuzz.py"}, "300", []string{"split"}},
	{"乱走", []string{"fuzz.py"}, "300", []string{""}},
	{"乱走，你随时按暂停、继续", []string{"fuzz.py"}, "300", []string{"resume"}},
	{"乱走，等满走了的开始", []string{"fuzz.py"}, "300", []string{"expired"}},
	{"乱走，乱序、重复、崩了", []string{"fuzz.py"}, "300", []string{"rough"}},
	{"乱走，全加上", []string{"fuzz.py"}, "300", []string{"resume,expired,rough"}},
	{"乱走，两条钩子倒了半拍", []string{"fuzz.py"}, "300", []string{"flip,expired"}},
	{"乱走，开发问问题", []string{"fuzz.py"}, "300", []string{"resume,ask,rough"}},
	{"乱走，查不出文件身份", []string{"fuzz.py"}, "300", []string{"blind,resume"}},
	{"乱走，查不出文件身份、问问题", []string{"fuzz.py"}, "300", []string{"blind,ask"}},
	{"乱走，查不出文件身份、问问题、暂停", []string{"fuzz.py"}, "300", []string{"blind,resume,ask"}},
	{"乱走，一轮写得很长", []string{"fuzz.py"}, "300", []string{"long,expired,rough"}},
	{"乱走，记录换了内容", []string{"fuzz.py"}, "300", []string{"resume,rough,flip,swap"}},
	{"乱走，查不出文件身份、记录换了内容", []string{"fuzz.py"}, "300", []string{"blind,ask,swap"}},
	{"乱走，查不出文件身份、乱序", []string{"fuzz.py"}, "300", []string{"blind,expired,rough"}},
	{"乱走，它干活时老在打字", []string{"fuzz.py"}, "300", []string{"chat"}},
	{"乱走，除了查不出身份全加上", []string{"fuzz.py"}, "300", []string{"resume,expired,rough,flip,ask,long,swap,chat"}},
}

func sessionCheck(t *testing.T, i int, runs, broken string) (string, error) {
	t.Helper()
	c := sessionChecks[i]
	args := append([]string{"-B", "testdata/" + c.Args[0]}, c.Args[1:]...)
	if c.Runs != "" {
		args = append(append(args, "0", runs), c.Tail...)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python3", args...)
	cmd.Env = append(slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "FW_OUTER_SKIP=") }), "BREAK="+broken)
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("%s 十分钟没跑完", c.Name)
	}
	return string(out), err
}

func TestSessionModel(t *testing.T) {
	for i, c := range sessionChecks {
		t.Run(c.Name, func(t *testing.T) {
			t.Parallel()
			runs := c.Runs
			if v := os.Getenv("FW_FUZZ"); v != "" {
				runs = v
			}
			out, err := sessionCheck(t, i, runs, "")
			if err != nil {
				t.Fatalf("不对（%v）：\n%s", err, out)
			}
			if lines := strings.Split(strings.TrimSpace(out), "\n"); c.Runs != "" {
				t.Log(strings.Join(lines, "\n")) // “不该有的 0 串”和每一查真的查到几串，一起看
			}
		})
	}
}

// 模型里每一处规矩都留了一个改坏的开关。一处改坏了哪样检验都看不出来，就是没有东西守着它。
// 改坏了再跑的时候，“有一查一串都没查到”不算抓到（见 fuzz.py）：第十版的 history 就是这样被当成有人守着的。
func TestSessionChecksCatchMistakes(t *testing.T) {
	if testing.Short() {
		t.Skip("要一两分钟")
	}
	src, err := os.ReadFile("testdata/model.py")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, m := range regexp.MustCompile(`BREAK [!=]= "([a-z-]+)"`).FindAllStringSubmatch(string(src), -1) {
		names = append(names, m[1])
	}
	slices.Sort(names)
	names = slices.Compact(names)
	if len(names) < 30 {
		t.Fatalf("没找全改坏的开关：%v", names)
	}
	for i, c := range sessionChecks { // 没改坏的，同样的串数先得是干净的
		if out, err := sessionCheck(t, i, "1500", ""); err != nil {
			t.Fatalf("没改坏，%s自己就不对：%s", c.Name, out)
		}
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for i, c := range sessionChecks {
				if out, err := sessionCheck(t, i, "1500", name); err != nil {
					first, _, _ := strings.Cut(out[strings.LastIndex(strings.TrimRight(out, "\n"), "\n")+1:], "\n")
					t.Logf("%s抓到：%.200s", c.Name, first)
					return
				}
			}
			// 最后一道关（nolast 是把它整个去掉）把后果挡住了：去掉它，再看定好的几串比不改坏时多不多错
			for i := range sessionChecks[:2] {
				if more := wrongLines(t, i, "nolast,"+name, wrongLines(t, i, "nolast", nil)); len(more) > 0 {
					t.Logf("被最后一道关挡着；去掉关，%s抓到：%.200s", sessionChecks[i].Name, more[0])
					return
				}
			}
			t.Error("改坏了，没有一样看得出来")
		})
	}
}

// wrongLines 是这样检验报出来的不对，不含 known 里已经有的。
func wrongLines(t *testing.T, i int, broken string, known []string) (wrong []string) {
	t.Helper()
	out, _ := sessionCheck(t, i, sessionChecks[i].Runs, broken)
	for line := range strings.Lines(out) {
		line, _, _ = strings.Cut(strings.TrimSpace(line), "；最短的一串")
		if !strings.HasPrefix(line, "种子") && !strings.HasPrefix(line, "对 ") && !strings.HasSuffix(line, " 对") && !slices.Contains(known, line) {
			wrong = append(wrong, line)
		}
	}
	return wrong
}
