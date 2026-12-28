package channel

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/issue"
	"github.com/ckanner/flywheel/internal/sandbox"
	"github.com/ckanner/flywheel/internal/sre"
	"github.com/ckanner/flywheel/internal/task"
)

// OnCall uses the local read-only snapshot. In particular, opening an issue
// never needs the daemon's endpoint, action token, runner or chat history.
type OnCall struct{ Dir string }

func LocalOnCall() OnCall {
	root := os.Getenv(sandbox.OnCallDirEnv)
	if root == "" {
		if home, err := os.UserHomeDir(); err == nil {
			root = filepath.Join(home, ".local/state/meclaw-oncall")
		}
	}
	return OnCall{Dir: root}
}

type Referral struct{ Key, URL string }

func (o OnCall) Issues() ([]Referral, error) {
	if !repository(o.Dir) {
		return nil, errors.New("请检查值班状态目录")
	}
	raw, e := evidence.Read(o.Dir, "episodes.json", 32<<20)
	if e != nil {
		return nil, errors.New("无法读取本机值班快照")
	}
	var episodes []struct{ EpisodeID, TriageState, IssueURL string }
	if task.DecodeInput(raw, &episodes) != nil {
		return nil, errors.New("值班快照不完整")
	}
	seen := map[string]bool{}
	var out []Referral
	for _, x := range episodes {
		if x.TriageState != "completed" || x.EpisodeID == "" {
			continue
		}
		ref, err := issue.Parse(x.IssueURL)
		if err != nil || seen[ref.URL()] {
			continue
		}
		seen[ref.URL()] = true
		// Bind the printed choice to the episode and destination, not list order.
		out = append(out, Referral{Key: sum([]string{x.EpisodeID, ref.URL()})[:24], URL: ref.URL()})
	}
	slices.SortFunc(out, func(a, b Referral) int { return strings.Compare(a.URL, b.URL) })
	return out, nil
}

func (o OnCall) Resolve(key string) (string, error) {
	refs, e := o.Issues()
	if e != nil {
		return "", e
	}
	var link string
	for _, r := range refs {
		if r.Key != key {
			continue
		}
		if link != "" {
			return "", errors.New("值班条目不唯一")
		}
		link = r.URL
	}
	if link == "" {
		return "", errors.New("值班条目不存在或已更新，请重新查看 fw oncall")
	}
	return link, nil
}

var errOnCallBusy = errors.New("本机值班插件可能正在接告警，不能重复认领。可用 fw oncall 接着查已关联的 issue")

// Check without starting or stopping the owner. Do not create a lock file,
// change its contents or keep a lease in someone else's state directory.
func (o OnCall) CheckOwner() error {
	if !repository(o.Dir) {
		return errors.New("请检查值班状态目录")
	}
	f, err := os.OpenFile(filepath.Join(o.Dir, "daemon.lock"), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return errors.New("无法确认本机值班插件是否在运行")
	}
	defer f.Close()
	if s, e := f.Stat(); e != nil || !s.Mode().IsRegular() || syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB) != nil {
		return errOnCallBusy
	}
	return nil
}

// Existing leases remain the hub's responsibility. Recheck immediately
// before each new claim, including retries after a long disconnection.
type ExclusiveAlerts struct {
	Hub
	Owner OnCall
}

// Wait before running the SDK or preparing any work. Check again in Claim
// since the plugin can take the lock while the SDK is running.
func (h ExclusiveAlerts) Eligible(ctx context.Context, episode json.RawMessage, at time.Time) (bool, error) {
	if e := h.Owner.CheckOwner(); e != nil {
		return false, e
	}
	return h.Hub.Eligible(ctx, episode, at)
}

func (h ExclusiveAlerts) Claim(ctx context.Context, id, worker, session string) (sre.Lease, error) {
	if e := h.Owner.CheckOwner(); e != nil {
		return sre.Lease{}, e
	}
	return h.Hub.Claim(ctx, id, worker, session)
}
