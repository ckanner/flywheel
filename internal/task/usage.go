package task

import "github.com/ckanner/flywheel/internal/lesson"

// Usage is a projection of accepted events. A development turn is counted
// once even if its log and several hooks describe it. Unobserved model-side
// retries and token estimates are never inferred.
type Usage struct {
	Corrections                      lesson.Facts `json:",omitempty"`
	PlanCalls, PlanTurns             int          `json:",omitempty"`
	Elapsed, WorkMS, WaitMS, QuotaMS int64
	Mode                             string
	Turns, Calls, Reviews, Decisions int
	FirstReview                      string
	History                          []RoundTime
	ModeStart                        int64
	Clock                            Runtime
}
type RoundTime struct {
	Number            int
	Outcome           string
	Started, Finished int64
}

// Runtime counts awake time on this boot. Moving the wall clock, sleep,
// or a reboot cannot inflate a duration. The wall timestamp remains on
// each event for display, independently of these intervals.
type Runtime struct {
	Boot     string
	ActiveMS int64
}

func RuntimeNow() Runtime {
	_, boot := Stamp()
	return Runtime{Boot: boot, ActiveMS: Awake()}
}

func (u Usage) Measured(now Runtime) Usage {
	if now.Boot == "" || now.ActiveMS < 0 {
		return u
	}
	if u.Clock.Boot != "" && u.Clock.Boot == now.Boot {
		dt := now.ActiveMS - u.Clock.ActiveMS
		if dt < 0 {
			return u
		}
		switch u.Mode {
		case "work":
			u.WorkMS += dt
		case "wait":
			u.WaitMS += dt
		case "quota":
			u.QuotaMS += dt
		default:
			return u
		}
		u.Elapsed += dt
	}
	if u.Elapsed == 0 {
		u.Elapsed = 1
	} // zero records an unfinished interval
	u.Clock = now
	return u
}
