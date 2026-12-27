package channel

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ckanner/flywheel/internal/flow"
	"github.com/ckanner/flywheel/internal/sre"
	"github.com/ckanner/flywheel/internal/task"
)

// Only confirmed submissions can enter the history supplied to prefetch.
// The local intent holds no routing authority or model-selected destination.
type Conclusion struct {
	At      int64  `json:"completedAtMs"`
	Outcome string `json:"lastOutcome"`
	Summary string `json:"lastSummary"`
}
type Submission struct {
	Paper, Digest string
	Prior         Conclusion
}

func (r *Route) confirm() {
	r.Completed, r.Lease.Completed, r.Sent, r.Last = true, true, r.Pending.Digest, r.Pending.Paper
	prior := r.Pending.Prior
	r.Prior = &prior
	r.Pending = nil
}
func (r *Route) lost() {
	r.Lost = true
	r.Lease = sre.Lease{}
}
func (d *Driver) reconcile(ctx context.Context, p Entry, r *Route) error {
	v, e := d.Hub.Receipt(ctx, r.AlertID)
	switch {
	case errors.Is(e, sre.ErrLost):
		r.lost()
	case e != nil:
		return e
	case v.EpisodeID != r.AlertID || v.ClaimedBy != r.Worker || v.ChatID != r.Chat || v.CardMessageID != r.Root:
		r.lost()
	case v.TriageState == "completed":
		var actual Analysis
		if task.DecodeInput(v.Analysis, &actual) != nil {
			return errors.New("未能核对中枢的结论")
		}
		switch sum(actual) {
		case r.Pending.Digest:
			r.confirm()
		case r.Sent:
			// The previous update stands. Re-read the live report on retry.
			r.Pending = nil
		default:
			r.lost()
		}
	case v.TriageState == "claimed" && !r.Completed && r.Lease.LeaseExpiresAtMS > d.now().UnixMilli():
		// The live report and queue must be checked again before retrying.
		r.Pending = nil
	default:
		r.lost()
	}
	if r.Lost {
		return d.Store.record(p, r, "lost")
	}
	return d.Store.record(p, r, "")
}

func family(id string) string {
	a := strings.SplitN(id, ":", 3)
	return strings.Join(a[:min(len(a), 2)], ":")
}

// Attach only this task's observed thread and up to three earlier findings
// in its own repository and alert family. A model cannot select a thread.
func Enrich(j *flow.StudyJob) error {
	q := j.Spec.Inquiry
	if q == nil || q.Study == nil || q.Study.Source == "" {
		return nil
	}
	m, e := flow.ReadMaterial(j.Home, j.ID, q.Study.Source)
	if e != nil || m.Source != "alert" {
		return e
	}
	st := Store{root: filepath.Join(j.Home, "inbound", "hub")}
	v, e := st.load()
	if e != nil {
		return e
	}
	current, ok := v.Routes["alert/"+m.Identity]
	if !ok || current.Lost || current.Task != j.ID || current.Initial != q.Study.Source || current.Repo != j.Spec.Main {
		return nil
	}
	j.ChatID, j.ThreadID = current.Chat, current.ThreadID
	j.History = history(v, current, time.Now())
	return nil
}
func history(v index, current Route, now time.Time) json.RawMessage {
	var past []Route
	for _, r := range v.Routes {
		if r.Source != "alert" || r.Repo != current.Repo || !r.Completed || r.Prior == nil || r.AlertID == current.AlertID || family(r.AlertID) != family(current.AlertID) || r.Prior.At > now.UnixMilli() || r.Prior.At < now.Add(-7*24*time.Hour).UnixMilli() {
			continue
		}
		past = append(past, r)
	}
	slices.SortFunc(past, func(a, b Route) int {
		if a.Prior.At > b.Prior.At {
			return -1
		}
		if a.Prior.At < b.Prior.At {
			return 1
		}
		return strings.Compare(a.AlertID, b.AlertID)
	})
	data := map[string]Conclusion{}
	for _, r := range past[:min(3, len(past))] {
		data[r.AlertID] = *r.Prior
	}
	return task.JSON(data)
}
