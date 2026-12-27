// Package evidence verifies a frozen candidate. All commands are selected from
// the approved project, never interpolated from a model reply.
package evidence

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"
)

type Outcome string

const (
	Pass      Outcome = "pass"
	Failed    Outcome = "fail"
	Skipped   Outcome = "skip"
	Ambiguous Outcome = "ambiguous"
)

type Test struct {
	Name    string
	File    string
	Outcome Outcome
	Detail  string
}
type Tests map[string]Test

func (t Tests) add(x Test) {
	if x.Name == "" {
		return
	}
	if _, dup := t[x.Name]; dup {
		x.Outcome = Ambiguous
	}
	t[x.Name] = x
}

var (
	goLine   = regexp.MustCompile(`^\s*--- (PASS|FAIL|SKIP): ([^ \t]+) \([0-9.]+s\)$`)
	tapLine  = regexp.MustCompile(`^\s*((?:not )?ok) [1-9]\d* - ([^\r\n]+?)(?:\s+#\s*(?i:(skip|todo))\b.*)?$`)
	unitLine = regexp.MustCompile(`^([^ ()]+) \([^)]+\) \.\.\. (ok|FAIL|ERROR|skipped(?: .*)?|expected failure|unexpected success)$`)
)

// OutputTests accepts terminal verdict lines, never "RUN", a bare name,
// a test count or the success status of a containing suite.
func OutputTests(out string) Tests {
	t := Tests{}
	for _, line := range strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n") {
		x := Test{Outcome: Pass}
		if m := goLine.FindStringSubmatch(line); m != nil {
			x.Name = m[2]
			switch m[1] {
			case "FAIL":
				x.Outcome = Failed
			case "SKIP":
				x.Outcome = Skipped
			}
		} else if m := tapLine.FindStringSubmatch(line); m != nil {
			x.Name = m[2]
			if m[1] == "not ok" {
				x.Outcome = Failed
			}
			if m[3] != "" {
				x.Outcome = Skipped
			}
		} else if m := unitLine.FindStringSubmatch(line); m != nil {
			x.Name = m[1]
			switch m[2] {
			case "ok":
			case "FAIL":
				x.Outcome = Failed
			case "ERROR", "unexpected success":
				x.Outcome = Ambiguous
			default:
				x.Outcome = Skipped
			}
		} else {
			continue
		}
		t.add(x)
	}
	return t
}

type problem struct {
	Message string `xml:"message,attr"`
	Text    string `xml:",chardata"`
}
type junitCase struct {
	Name    string   `xml:"name,attr"`
	File    string   `xml:"file,attr"`
	Class   string   `xml:"classname,attr"`
	Status  string   `xml:"status,attr"`
	Result  string   `xml:"result,attr"`
	Skip    *problem `xml:"skipped"`
	Failure *problem `xml:"failure"`
	Err     *problem `xml:"error"`
}

// JUnit rejects partial documents and ambiguous or incomplete statuses.
// When configured, a report is authoritative even if stdout disagrees.
func JUnit(b []byte) (Tests, error) {
	t := Tests{}
	d := xml.NewDecoder(bytes.NewReader(b))
	stack := []string{}
	done := false
	bad := fmt.Errorf("JUnit 报告缺失、截断或格式不正确")
	for {
		token, e := d.Token()
		if e == io.EOF {
			break
		}
		if e != nil {
			return nil, bad
		}
		switch v := token.(type) {
		case xml.StartElement:
			if done || len(stack) > 100 {
				return nil, bad
			}
			n := v.Name.Local
			parent := ""
			if len(stack) > 0 {
				parent = stack[len(stack)-1]
			}
			if n == "testcase" && parent == "testsuite" {
				var c junitCase
				if d.DecodeElement(&c, &v) != nil || strings.TrimSpace(c.Name) == "" {
					return nil, bad
				}
				x := Test{File: c.File, Name: c.Name, Outcome: Pass}
				switch strings.ToLower(c.Status) {
				case "", "pass", "passed", "run", "success", "completed":
				case "skip", "skipped", "disabled", "notrun", "pending", "ignored":
					x.Outcome = Skipped
				default:
					x.Outcome = Ambiguous
				}
				switch strings.ToLower(c.Result) {
				case "", "pass", "passed", "completed", "success":
				default:
					x.Outcome = Ambiguous
				}
				if c.Failure != nil {
					x.Outcome = Failed
					x.Detail = c.Class + "\n" + c.Failure.Message + "\n" + c.Failure.Text
				}
				if c.Err != nil {
					x.Outcome = Ambiguous
				}
				if c.Skip != nil {
					x.Outcome = Skipped
				}
				t.add(x)
				continue
			}
			if n != "testsuite" && n != "testsuites" {
				if parent == "" || n == "testcase" || d.Skip() != nil {
					return nil, bad
				}
				continue
			}
			stack = append(stack, n)
		case xml.EndElement:
			if len(stack) == 0 {
				return nil, bad
			}
			stack = stack[:len(stack)-1]
			done = len(stack) == 0
		case xml.CharData:
			if len(bytes.TrimSpace(v)) != 0 {
				return nil, bad
			}
		case xml.Directive:
			return nil, bad
		}
	}
	if !done || len(t) == 0 {
		return nil, bad
	}
	return t, nil
}
func number(out string) (float64, error) {
	var values []float64
	for _, line := range strings.Split(out, "\n") {
		if v, ok := strings.CutPrefix(line, "FW_METRIC="); ok {
			x, e := strconv.ParseFloat(strings.TrimSpace(v), 64)
			if e != nil || math.IsInf(x, 0) || math.IsNaN(x) {
				return 0, fmt.Errorf("量到的数值无效")
			}
			values = append(values, x)
		}
	}
	if len(values) != 1 {
		return 0, fmt.Errorf("需要一行 FW_METRIC=数值")
	}
	return values[0], nil
}
