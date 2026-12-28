package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/host"
	ghissue "github.com/ckanner/flywheel/internal/issue"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
	"github.com/ckanner/flywheel/internal/terminal"
	"golang.org/x/sys/unix"
)

const panelEnv = "_FW_PANEL_VERSION"

var errOldPanel = errors.New("这一版已经变了，请重新选择")

// These collections are omitted from state.json when empty. The judge
// may still hold an allocated, empty collection after clearing a hold.
// Use exactly the value a reader of the published state sees.
func pageOptional[T []string | map[string]task.Moment | map[string]task.Certificate](v T) T {
	if len(v) == 0 {
		return nil
	}
	return v
}

// Time, spinners and diagnostic refreshes do not invalidate an answer.
// A new task incarnation, contract, wait, hold, or candidate always does.
func pageVersion(instance, order string, s *task.State) string {
	if s == nil || s.Gate == nil || instance == "" || order == "" {
		return ""
	}
	g := s.Gate
	return agreement.Digest(string(task.JSON([]any{instance, order, g.Segment, g.Contract, g.Launch, g.Wait, g.Rework, g.Paused, g.Quota, g.Done, s.Held, s.MapHold, s.Parked, s.Service, pageOptional(s.HeldAt), pageOptional(s.HookAsked), s.Question, s.Dispute, s.Stopped, s.StopComplete, s.Delivery, s.Public, s.Shelved, pageOptional(s.Reports), pageOptional(s.Unread), s.Plan, s.Report, s.Study, s.CurrentBuild})))
}

// An idle tree can gain or lose a pending request without a new event.
// Keep this out of refresh(), which is also called while handling mailbox errors.
func (j *runner) refreshDelivery() {
	if !slices.Equal(j.Unread, j.computeUnread()) {
		j.publish()
		return
	}
	j.refresh()
}

// A request file can arrive or disappear after the last display update.
// Recheck its presence before acting on a versioned delivery button.
func (j *runner) matchesView(m task.Message) bool {
	if isPageOp(m.Op) {
		files, err := j.readUnread()
		if err != nil || !slices.Equal(files, j.Unread) {
			return false
		}
	}
	return m.View == pageVersion(task.Instance(), task.Config.Version(), j.State)
}

func readPublished() (published, error) {
	var p published
	if !task.Current() {
		return p, errOldPanel
	}
	if e := task.ReadJSON(task.Dir+"state.json", &p); e != nil {
		return p, e
	}
	if p.State == nil || p.Gate == nil {
		return p, errors.New("裁判还没有发布状态")
	}
	return p, nil
}

// Called in the ctl process after pinning the task directory. Never infer
// acknowledgement of a new hook warning from an older continue button.
func checkPanelVersion(want string) (*task.State, error) {
	if want == "" {
		return nil, nil
	}
	if e := task.CheckInstance(false); e != nil {
		return nil, e
	}
	p, e := readPublished()
	if e != nil {
		return nil, e
	}
	spec := task.OptionalSpec()
	spec.Activate(p.CurrentBuild)
	if pageVersion(task.Instance(), spec.Version(), p.State) != want {
		return nil, errOldPanel
	}
	return p.State, nil
}

type bulletin struct {
	what string
	when time.Time
}
type dashboard struct {
	notes    atomic.Pointer[deliveryNotes]
	spec     task.Spec
	origin   string
	notice   atomic.Pointer[bulletin]
	outbound atomic.Pointer[ghissue.Preview]
}

func runScreen(spec task.Spec, h *host.Host) proc.Screen {
	block := os.Getenv("REX_BLOCK")
	if spec.Version() == "" || block == "" || h.Mode != "rex" {
		return nil
	}
	if _, e := unix.IoctlGetWinsize(int(os.Stdout.Fd()), unix.TIOCGWINSZ); e != nil {
		return nil
	}
	return func() (func(string), func()) {
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		d := &dashboard{spec: spec, origin: block}
		go func() {
			defer close(done)
			if e := proc.Protect(func() {
				task.Check(terminal.Run(ctx, terminal.Source{Read: d.read, Do: d.perform}))
			}); e != nil {
				fmt.Fprintln(os.Stderr, "不能显示面板，请用", task.Ctl("state", task.ID, task.Home), e)
			}
		}()
		return func(text string) { d.notice.Store(&bulletin{strings.TrimSpace(text), time.Now()}) }, func() {
			cancel()
			select {
			case <-done:
			case <-time.After(time.Second):
			}
		}
	}
}

func (d *dashboard) read(ctx context.Context) (screen terminal.Screen, err error) {
	err = proc.Protect(func() {
		task.Check(ctx.Err())
		p, e := readPublished()
		task.Check(e)
		view := d.view(p)
		view.switchButton(d.spec, p.State)
		paintUsage(&view.Page, p.State, task.RuntimeNow())
		if b := d.notice.Load(); b != nil && time.Since(b.when) < 8*time.Second {
			view.Page.Hint = b.what
		}
		var f proc.Failure
		if task.ReadJSON(task.Dir+"failure.json", &f) == nil && f.Held && f.Recovered == 0 {
			view.fault(f.String(), p.Service, d.spec.Limits)
		}
		view.Reduce = os.Getenv("FW_REDUCE_MOTION") == "1"
		screen = view.Screen
	})
	return
}

func (d *dashboard) perform(ctx context.Context, i terminal.Intent) (result terminal.Result, err error) {
	err = proc.Protect(func() {
		task.Check(ctx.Err())
		p, e := readPublished()
		task.Check(e)
		view := d.view(p)
		view.switchButton(d.spec, p.State)
		var f proc.Failure
		if task.ReadJSON(task.Dir+"failure.json", &f) == nil && f.Held && f.Recovered == 0 {
			view.fault(f.String(), p.Service, d.spec.Limits)
		}
		if i.Version != view.Version || i.Version == "" {
			task.Check(errOldPanel)
		}
		args, e := view.command(i)
		task.Check(e)
		if view.mailVersion != "" {
			i.Version = view.mailVersion
		}
		switch args[0] {
		case "issue-plan", "issue-cancel", "issue-send":
			result.Note, e = d.issueAction(ctx, p, args)
			task.Check(e)
			return
		case "remember":
			result.Note, e = rememberForLater(i.Version, args[1])
			task.Check(e)
			return
		case "learn":
			spec := d.spec
			spec.Activate(p.CurrentBuild)
			_, e = learn(ctx, spec, p.State, args[1:])
			task.Check(e)
			result.Note = "已更新本项目的经验"
			return
		case "repair":
			result.Note, e = d.repair(ctx, p, args[1])
			task.Check(e)
			return
		case "pick":
			result.Note, e = d.replaceKind(ctx, p, i.Version)
			task.Check(e)
			return
		case "drawer":
			task.Check(host.Load().Show(ctx, d.origin, args[1], i.Version))
			return
		case "zoom", "focus", "chat":
			task.Check(host.Load().Navigate(ctx, args[0], d.origin))
			return
		}
		// This child goes through the same mailbox and validator as a
		// command-line request, including its generation and last-turn checks.
		c := exec.CommandContext(ctx, task.Self, append([]string{"ctl", args[0], task.ID}, args[1:]...)...)
		c.Env = append(os.Environ(), panelEnv+"="+i.Version)
		c.WaitDelay = time.Second
		out, e := c.CombinedOutput()
		msg := strings.TrimSpace(string(out))
		if e != nil {
			if msg != "" {
				task.Check(errors.New(msg))
			}
			task.Check(e)
		}
		result.Note = "已收下"
		if msg != "" && args[0] != "resume" {
			result.Note = msg
		}
	})
	return
}

type livePage struct {
	notes *deliveryNotes
	terminal.Screen
	mailVersion string
	bindings    map[string][]string
}

func (v livePage) command(i terminal.Intent) ([]string, error) {
	args := slices.Clone(v.bindings[i.Key])
	if len(args) == 0 || i.Version == "" || i.Version != v.Version {
		return nil, errOldPanel
	}
	for _, a := range slices.Concat(v.Page.Actions, v.More) {
		if a.Key == i.Key && a.Disabled != "" {
			return nil, errors.New(a.Disabled)
		}
	}
	if xs := v.Options[i.Key]; len(xs) > 0 {
		if !slices.Contains(xs, i.Text) {
			return nil, errOldPanel
		}
		args = append(args, i.Text)
	} else if v.Inputs[i.Key] != "" {
		if strings.TrimSpace(i.Text) == "" || len(i.Text) > 16<<10 || strings.IndexByte(i.Text, 0) >= 0 {
			return nil, errors.New("请写下内容")
		}
		args = append(args, i.Text)
	} else if i.Text != "" {
		return nil, errOldPanel
	}
	if args[0] == "suggest" || args[0] == "remember" {
		if v.notes == nil || v.notes.version != v.Version || v.Inputs[i.Key] == "" {
			return nil, errOldPanel
		}
		message, e := v.notes.choose(i.Text)
		if e != nil {
			return nil, e
		}
		args[len(args)-1] = message
		if args[0] == "suggest" {
			args[0] = "rework"
		}
	}
	return args, nil
}
