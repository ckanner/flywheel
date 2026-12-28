package hook

import (
	"fmt"

	"github.com/ckanner/flywheel/internal/task"
)

func deferred(s *task.State) bool {
	d := s.DeferredMail
	if d == nil || s.Gate == nil {
		return false
	}
	l := s.Gate.Letter
	return l != nil && l.ID == d.Letter && l.Knock == d.Knock && l.State != "void" && l.State != "done"
}

// A late notification may arrive between filing a question/dispute and the
// gate receiving its result. Withhold the work from that notification only.
// The gate still owns receipts, retries and terminal states. Its next knock
// can reuse the same letter and must carry its original text unmodified.
func deliveryText(s *task.State, id int, body string) string {
	if !deferred(s) || s.DeferredMail.Letter != id {
		return body
	}
	return fmt.Sprintf("# 第 %d 封信\n状态：有效\n约定：第 %d 版\n\n上一轮的问题或申诉正在处理。这次请结束本轮，不要修改文件，不要写回执。等下一次敲门。\n", id, s.Gate.Letter.Key.Contract)
}
