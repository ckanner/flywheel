package agreement

import (
	"strings"
	"testing"
)

const examplePage = `# 汇总行
> 原话：打印总件数
交：代码
大小：小　只有一处
样子：不用　只动终端输出
碰到：src/** tests/
## 要做
- R1 列表最后打印总件数
## 不做
- N1 不打印金额
## 验收
- A1 [检查，现在不过] go test -v ./... （R1）
  - A1.1 输入两件，输出 2
- A0 [检查，现在就过] go vet ./... （别弄坏原来的）
- A2 [你看] 文案
`

func TestSinglePage(t *testing.T) {
	p, err := Parse(examplePage)
	if err != nil || p.Criteria[0].Cases[0].ID != "A1.1" || p.Criteria[1].Text != "go vet ./..." || p.Hash == Digest(examplePage+"\n") {
		t.Fatal(p, err)
	}
	for _, replace := range [][2]string{
		{"（R1）", ""}, {"R1）", "R2）"}, {"R1）", "R1 R1）"}, {"  - A1.", "- A1."}, {"A1.1", "A2.2"}, {"A1.1", "A1.2 正常\n  - A1.2"}, {"A0", "A1"},
		{"现在不过", "未知"}, {"现在不过", "还没有"}, {"src/**", "../src"}, {"src/**", "/src"}, {"不用　只动终端输出", "不用"}, {"不用", "要出稿"},
		{"## 不做", "## 不做\n## 不做"}, {"## 验收", "## 验货"}, {"## 要做", "允许改的测试：tests/**\n## 要做"}, {"A2 [你看]", "A2 [它看]"}, {"文案", "文案\n## 待选\n- 单位"},
	} {
		t.Run(replace[1], func(t *testing.T) {
			if _, e := Parse(strings.Replace(examplePage, replace[0], replace[1], 1)); e == nil {
				t.Fatalf("silently accepted %q", replace)
			}
		})
	}
}
func TestBySegment(t *testing.T) {
	s := strings.NewReplacer("小　", "大　", "## 不做", "- R2 输出单位\n## 不做").Replace(examplePage) + `- A3 [评审] 输出单位（R2）
- A4 [评审] 件数和单位同一行 (R1,R2)
## 分段
- S1 件数（R1）
- S2 单位（R2）
`
	p, e := Parse(s)
	if e != nil || len(p.ForSegment(1)) != 2 || len(p.ForSegment(2)) != 4 || len(p.ForSegment(0)) != 5 {
		t.Fatal(p, e)
	}
	for _, bad := range []string{strings.Replace(s, "输出单位（R2）", "输出单位（R1 R2）", 1), strings.Replace(s, "S2 单位（R2）", "S2 单位（R1）", 1)} {
		if _, e := Parse(bad); e == nil {
			t.Fatal("invalid segment assignment")
		}
	}
}
