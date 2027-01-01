package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/ckanner/flywheel/internal/flow"
	"github.com/ckanner/flywheel/internal/panel"
	"github.com/ckanner/flywheel/internal/project"
	"github.com/ckanner/flywheel/internal/task"
	"github.com/ckanner/flywheel/internal/terminal"
	"golang.org/x/sys/unix"
)

func viewKeys(v *livePage, changes bool) {
	if changes {
		v.more("d", "改动", "drawer", "d")
		v.more("e", "证据", "drawer", "e")
	}
	v.more("l", "日志", "drawer", "l")
}
func viewTask(id, kind, version string) error {
	if kind == "v" {
		task.Init("preview", id)
	} else {
		task.Init("view", id)
	}
	if !task.Attach() {
		return errOldPanel
	}
	ok, _, err := task.BindInstance("state", task.Instance())
	if err != nil {
		return err
	}
	if !ok || version == "" {
		return errOldPanel
	}
	s, err := checkPanelVersion(version)
	if err != nil {
		return err
	}
	c := task.OptionalSpec()
	c.Activate(s.CurrentBuild)
	ctx := context.Background()
	if kind == "v" {
		return previewTask(c, s, version, true)
	}
	page, e := drawer(ctx, id, c, s, kind)
	if e != nil {
		return e
	}
	// Views are snapshots. They have no ledger write path and no actions
	// that can acknowledge a question, promote a result or update a ref.
	screen := terminal.Screen{Page: page, Version: version, Reduce: true}
	return terminal.Run(ctx, terminal.Source{
		CanQuit: true, Read: func(context.Context) (terminal.Screen, error) { return screen, nil },
		Do: func(_ context.Context, i terminal.Intent) (terminal.Result, error) {
			return terminal.Result{Close: i.Key == "q"}, nil
		},
	})
}
func drawer(ctx context.Context, id string, c task.Spec, s *task.State, kind string) (panel.Page, error) {
	p := panel.Page{ID: id, Title: c.Name, Full: true, State: panel.Paused, Status: s.Line, Step: 4, Hint: "上下翻看 · q 关闭", Actions: []panel.Button{{Key: "q", Text: "关闭"}}}
	switch kind {
	case "l":
		p.Tag = "日志"
		lines, e := logRows(task.Dir)
		if e != nil {
			return p, e
		}
		p.Sections = []panel.Section{{Title: "最近事件 · 新的在前", Rows: lines}}
		return p, nil
	case "d", "e":
	default:
		return p, errors.New("未知视图")
	}
	if c.Inquiry != nil && c.Inquiry.Study != nil {
		if kind != "e" || s.Study == nil || s.Study.Snapshot == "" {
			return p, errors.New("调查现场还没取到")
		}
		r, e := flow.LoadScene(task.Dir, s.Study.Snapshot)
		if e != nil {
			return p, e
		}
		p.Tag = "调查凭据"
		for _, f := range r.Facts {
			p.Sections = append(p.Sections, textSection(strings.Join([]string{f.ID, f.Tool, f.At}, " · "), strings.Join([]string{f.Query, f.From + " " + f.To, f.Problem, f.Text}, "\n")))
		}
		return p, nil
	}
	if c.Inquiry != nil {
		if kind != "e" || s.Report == nil {
			return p, errors.New("没有完成的独立评审")
		}
		r := s.Report
		p.Step = 0
		p.Tag = "独立评审"
		p.Status = r.Title
		p.Detail = r.Limit
		p.Sections = []panel.Section{textSection("版本", r.Commit), textSection("结论", r.Summary)}
		for _, f := range r.Rows {
			p.Sections = append(p.Sections, textSection(fmt.Sprintf("%s · %s L%d–%d", f.Severity, f.Path, f.Start, f.End), strings.Join([]string{f.Advisory, f.Trigger, f.Impact, f.Quote, f.Fix}, "\n")))
		}
		for _, x := range r.Checked {
			p.Sections = append(p.Sections, textSection(fmt.Sprintf("阅读证据 · %s L%d–%d", x.Path, x.Start, x.End), x.Quote))
		}
		if len(r.Skipped) > 0 {
			p.Sections = append(p.Sections, textSection("跳过", strings.Join(r.Skipped, "\n")))
		}
		return p, nil
	}
	o, e := flow.Load(task.Home, id, c)
	if e != nil {
		return p, e
	}
	if kind == "e" {
		p.Tag = "证据"
		p.Sections, e = caseRows(s, c)
		return p, e
	}
	p.Tag = "改动"
	start, end := o.Commit, ""
	if d := s.Delivery; d != nil && (s.Gate.Done || deliveryPage(s)) && (d.Status == task.Applied || d.Status == task.Reviewed) {
		end = d.End
	} else if w := s.Gate.Wait; w != nil && w.Kind == "deliver" && w.Key != nil {
		end = w.Key.Code
	} else if r := s.Gate.Last; r != nil && r.Key.Contract == s.Gate.Contract {
		end = r.Key.Code
	}
	if end == "" {
		return p, errors.New("还没有已查过的候选")
	}
	p.Detail = shortCode(start) + " → " + shortCode(end)
	diff, err := (project.Git{Dir: o.Root}).ChangeText(ctx, start, end)
	if err != nil {
		return p, err
	}
	sec := panel.Section{Title: "与开工提交比较"}
	for line := range strings.Lines(diff) {
		row := panel.Row{Text: strings.TrimSuffix(line, "\n")}
		if strings.HasPrefix(line, "+") {
			row.State = panel.Verified
		} else if strings.HasPrefix(line, "-") {
			row.State = panel.Returned
		}
		sec.Rows = append(sec.Rows, row)
		if len(sec.Rows) == 2000 {
			sec.Rows = append(sec.Rows, panel.Row{Text: "只显示前 2000 行，完整改动请按上面的两个版本查看"})
			break
		}
	}
	if len(sec.Rows) == 0 {
		sec.Rows = []panel.Row{{Text: "没有差异"}}
	}
	p.Sections = []panel.Section{sec}
	return p, nil
}
func logRows(dir string) ([]panel.Row, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.OpenFile("events.jsonl", os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("没有可读事件日志")
	}
	start := max(int64(0), info.Size()-(2<<20))
	data, err := io.ReadAll(io.NewSectionReader(f, start, info.Size()-start))
	if err != nil {
		return nil, err
	}
	var rows []panel.Row
	lines := bytes.Split(data, []byte{'\n'})
	if start != 0 {
		lines = lines[1:]
	}
	for _, line := range slices.Backward(lines) {
		if len(line) == 0 {
			continue
		}
		var event struct {
			Seq  int
			At   int64
			Kind string
			Data struct{ Refusal, Problem string }
		}
		if e := json.Unmarshal(line, &event); e != nil {
			rows = append(rows, panel.Row{Text: "记录未写全或读不清", State: panel.Returned})
			continue
		}
		rows = append(rows, panel.Row{Text: fmt.Sprintf("%d  %s", event.Seq, event.Kind), Right: time.UnixMilli(event.At).Format("15:04:05"), Note: strings.TrimSpace(event.Data.Problem + " " + event.Data.Refusal)})
		if len(rows) >= 120 {
			break
		}
	}
	return rows, nil
}
func caseRows(s *task.State, c task.Spec) ([]panel.Section, error) {
	var sections []panel.Section
	for _, k := range slices.Sorted(maps.Keys(s.Reports)) {
		cert := s.Reports[k]
		if cert.Order != c.Order || cert.Instance != task.Instance() {
			continue
		}
		r, err := flow.Restore(task.Dir, cert)
		if err != nil {
			return nil, err
		}
		section := panel.Section{Title: k, Right: shortCode(cert.SHA)}
		if d := r.Checks; d != nil {
			for _, n := range slices.Sorted(maps.Keys(d.Items)) {
				x := d.Items[n]
				row := panel.Row{Text: n, Note: x.Detail, Right: fmt.Sprintf("退出 %d · %s", x.Exit, shortCode(x.Digest)), State: panel.Returned}
				if x.OK {
					row.State = panel.Verified
				}
				section.Rows = append(section.Rows, row)
			}
		}
		if r.Checks != nil {
			for _, x := range r.Checks.Exempt {
				section.Rows = append(section.Rows, panel.Row{Text: "已放过的旧失败 · " + x})
			}
		}
		if r.Review != nil {
			for _, x := range r.Review.New {
				note := "未采纳为阻塞项"
				if x.Admission.Admitted {
					note = "已采纳为阻塞项"
				}
				section.Rows = append(section.Rows, panel.Row{Text: x.Finding.ID + " " + x.Finding.Fix, Note: note})
			}
		}
		var notes deliveryNotes
		notes.add(r)
		for _, x := range notes.items {
			section.Rows = append(section.Rows, panel.Row{Text: "建议 " + x.ID + " · " + x.Text})
		}
		for _, x := range notes.left {
			section.Rows = append(section.Rows, panel.Row{Text: x})
		}
		for _, v := range r.Matrix {
			section.Rows = append(section.Rows, panel.Row{Text: v.ID + " " + v.Conclusion, Note: v.Where})
		}
		if trial := r.Trial; trial != nil {
			for i, m := range trial.Marks {
				o := trial.Observations[i]
				row := panel.Row{Text: m.ID + " " + o.Action, Right: m.Conclusion + " · " + trial.Reader, Note: o.Seen + " · " + m.Why + " · " + cert.Dir + "/proof/" + o.Artifact, State: panel.Returned}
				if m.Conclusion == "通过" {
					row.State = panel.Verified
				}
				section.Rows = append(section.Rows, row)
			}
		}
		for _, f := range r.Failures() {
			section.Rows = append(section.Rows, panel.Row{Text: f.ID + " " + f.Text, State: panel.Returned})
		}
		if len(section.Rows) > 0 {
			sections = append(sections, section)
		}
	}
	if len(sections) == 0 {
		return []panel.Section{{Title: "核对进度", Rows: []panel.Row{{Text: "这一版还没有可用的收据"}}}}, nil
	}
	return sections, nil
}
