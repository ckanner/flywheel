package flow

import (
	"errors"
	"github.com/ckanner/flywheel/internal/agreement"
	cv "github.com/ckanner/flywheel/internal/converge"
	"github.com/ckanner/flywheel/internal/task"
	"strings"
)

func objectionID(d task.Request) string { return agreement.Digest(string(task.JSON(d))) }
func parseDispute(d task.Request) (cv.Dispute, error) {
	var value cv.Dispute
	if strings.HasPrefix(d.Evidence, "N") && !strings.ContainsAny(d.Evidence, " \t\n") {
		return cv.Dispute{FindingID: d.Issue, Kind: cv.DisputeNonGoal, NonGoalID: d.Evidence}, nil
	}
	if err := task.DecodeInput([]byte(d.Evidence), &value); err != nil || value.FindingID != d.Issue {
		return value, errors.New("申诉需要对应的非目标编号或反例测试")
	}
	return value, nil
}
