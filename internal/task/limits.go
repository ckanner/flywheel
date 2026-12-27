package task

import "errors"

// Limits are frozen at intake. No limit applies to the number of rounds.
type Limits struct {
	Stall int64 `toml:"stall_seconds"`
	Work  int64 `toml:"work_seconds"`
	Calls int   `toml:"calls"`
}

func (l Limits) Check() error {
	if l.Stall < 0 || l.Stall > 86400 || l.Work < 0 || l.Work > 365*86400 || l.Calls < 0 || l.Calls > 1000000 {
		return errors.New("资源上限无效，等待最多一天，工作时间最多一年，调用上限最多一百万次")
	}
	return nil
}
func (l Limits) Filled() Limits {
	if l.Stall == 0 {
		l.Stall = 780
	}
	if l.Calls == 0 {
		l.Calls = 400
	}
	if l.Work == 0 {
		l.Work = 28800
	}
	return l
}

type Allowance struct {
	WorkMS int64
	Calls  int
}

func (u Usage) Spent() Allowance {
	return Allowance{u.WorkMS, u.Calls + u.PlanTurns + u.Turns}
}
func (l Limits) Remaining(start, spent Allowance) Allowance {
	return Allowance{max(0, l.Work*1000-(spent.WorkMS-start.WorkMS)), max(0, l.Calls-(spent.Calls-start.Calls))}
}
