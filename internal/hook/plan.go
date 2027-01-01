package hook

import (
	"path/filepath"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

func waitFolder(role string) string {
	if role == "plan" {
		return "plan-wait"
	}
	return "wait"
}
func PlanNote(p *task.PlanState) string {
	return "飞轮规划反馈 " + p.Version[:min(12, len(p.Version))] + "，请读 .fw/feedback.json，按意见完善草稿。"
}
func PlanKnock(s *task.State, r proc.Record) (bool, error) {
	return notify("plan", 1, r, PlanNote(s.Plan))
}
func PlanQueue(s *task.State, r proc.Record) *proc.JobRun {
	out := filepath.Join(task.Dir, "queue", task.Token())
	task.Mk(out)
	req := request(task.Config.Planner(), "plan", 1, s.PlanThread, PlanNote(s.Plan))
	c := req.Queue()
	task.Check(req.Prepare(c))
	vars := append(c.Env, "FW_HOME="+task.Home, task.InstanceEnv(), "FW_OUT="+out)
	return proc.Start("queue", c.Args, req.Tree, out, vars, "plan", s.Plan.Version, string(r.SeatGen), s.PlanThread)
}
