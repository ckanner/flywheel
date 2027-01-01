package evidence

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/task"
)

// Only the judge loads this file. The developer gets the public projection,
// not a path in the user's workspace or a command that can read the answers.
const SetLimit = 1 << 20

type Sample struct {
	ID       string `json:"id"`
	Input    string `json:"input"`
	Expect   string `json:"expect"`
	Private  bool   `json:"private"`
	Required bool   `json:"required"`
}
type Set struct {
	Cases []Sample `json:"cases"`
}
type Grade struct {
	ID       string   `json:"id"`
	Count    int      `json:"count"`
	Visible  []string `json:"visible"`
	Required []string `json:"required"`
}

var sampleID = regexp.MustCompile(`^C[1-9][0-9]{0,5}$`).MatchString

func ParseSet(b []byte) (Set, error) {
	var none Set
	var data struct {
		Cases []struct {
			ID                string
			Input, Expect     *string
			Private, Required *bool
		}
	}
	// Error text from a JSON decoder can include part of a private example.
	invalid := errors.New("题集需要 2 至 100 个完整的 UTF-8 样例，最多 1 MiB")
	if len(b) > SetLimit || !utf8.Valid(b) || task.DecodeInput(b, &data) != nil || len(data.Cases) < 2 || len(data.Cases) > 100 {
		return none, invalid
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if d.Decode(&data) != nil {
		return none, invalid
	}
	ids, inputs := map[string]bool{}, map[string]bool{}
	var out Set
	public := 0
	for i, x := range data.Cases {
		if !sampleID(x.ID) || ids[x.ID] || x.Input == nil || x.Expect == nil || x.Private == nil || x.Required == nil || inputs[*x.Input] || len(*x.Input) > 64<<10 || len(*x.Expect) > 64<<10 {
			return none, fmt.Errorf("第 %d 个样例不完整、过长或与其他样例重复", i+1)
		}
		ids[x.ID], inputs[*x.Input] = true, true
		if !*x.Private {
			public++
		}
		out.Cases = append(out.Cases, Sample{x.ID, *x.Input, *x.Expect, *x.Private, *x.Required})
	}
	if public == 0 || public == len(out.Cases) {
		return none, errors.New("题集须同时有公开和保留样例")
	}
	if len(task.JSON(out)) > SetLimit {
		return none, invalid
	}
	return out, nil
}
func (s Set) Grade() Grade {
	g := Grade{ID: agreement.Digest(string(task.JSON(s))), Count: len(s.Cases)}
	for _, x := range s.Cases {
		if !x.Private {
			g.Visible = append(g.Visible, x.ID)
		}
		if x.Required {
			g.Required = append(g.Required, x.ID)
		}
	}
	return g
}
func (s Set) Public() Set {
	return Set{Cases: slices.DeleteFunc(slices.Clone(s.Cases), func(x Sample) bool { return x.Private })}
}
func SampleDir(home string, create bool) (string, error) {
	if !filepath.IsAbs(home) {
		return "", errors.New("缺少题集目录")
	}
	dir := filepath.Join(home, "samples")
	if create {
		if e := os.Mkdir(dir, 0700); e != nil && !os.IsExist(e) {
			return "", e
		}
	}
	info, e := os.Lstat(dir)
	if e != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return "", errors.New("题集目录不可用或权限过宽")
	}
	return dir, nil
}
func LoadSet(home, id string) (Set, error) {
	var zero Set
	if !agreement.SuiteID(id) {
		return zero, errors.New("无效的题集编号")
	}
	dir, e := SampleDir(home, false)
	if e != nil {
		return zero, e
	}
	raw, e := Read(dir, id+".json", SetLimit)
	if e != nil || agreement.Digest(string(raw)) != id {
		return zero, errors.New("题集缺失或内容已变更")
	}
	set, e := ParseSet(raw)
	if e != nil || set.Grade().ID != id {
		return zero, errors.New("题集与批准的版本不符")
	}
	return set, nil
}

// The program gets exactly one input on stdin per fresh copy. Never forward
// its output, including stderr, even for a failing or oversized response.
func (l Lab) grade(ctx context.Context, src string, c agreement.Command, prep Prepare) (Result, error) {
	var r Result
	t := c.Metric
	set, e := LoadSet(l.Home, t.Suite)
	if e != nil {
		return r, e
	}
	g := set.Grade()
	if t.Threshold > float64(g.Count) || t.Threshold <= 0 || t.Relation != ">=" || t.Samples < 2 || t.Samples > 100 || t.Samples*g.Count > 1000 || c.Report != "" {
		return r, errors.New("题集、目标分或执行次数无效，重复次数乘题数上限 1000")
	}
	r.Grade = &g
	r.Tests = Tests{}
	var points float64
	for _, x := range set.Cases {
		got, e := l.run(ctx, src, c, prep, &x)
		if e != nil {
			if ctx.Err() != nil {
				return Result{}, ctx.Err()
			}
			return Result{}, errors.New("评分未完整执行，请核对环境、超时和评分命令")
		}
		if got.Exit != 0 {
			return Result{Exit: got.Exit, Output: "评分程序异常退出"}, nil
		}
		ok := got.Output == x.Expect
		if ok {
			points++
		} else if x.Required {
			r.Missed = append(r.Missed, x.ID)
		}
		if !x.Private {
			result := Pass
			if !ok {
				result = Failed
			}
			r.Tests[x.ID] = Test{File: "suite", Name: x.ID, Outcome: result}
		}
	}
	r.Metric = &points
	r.Output = fmt.Sprintf("总分 %g/%d", points, g.Count)
	return r, nil
}

func mappedSample(ref string, tests Tests) (Test, error) {
	id, ok := strings.CutPrefix(ref, "suite#")
	tc, ran := tests[id]
	if !ok || !ran || tc.Name != id || tc.File != "suite" {
		return Test{}, errors.New("请用 suite#题号 对应实际跑过的公开样例")
	}
	return tc, nil
}
