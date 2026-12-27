package task

// Usage is a projection of accepted events. A development turn is counted
// once even if its log and several hooks describe it. Unobserved model-side
// retries and token estimates are never inferred.
type Usage struct {
	PlanCalls, PlanTurns             int `json:",omitempty"`
	At, WorkMS, WaitMS, QuotaMS      int64
	Mode                             string
	Turns, Calls, Reviews, Decisions int
	FirstReview                      string
	History                          []RoundTime
	Since                            int64
}
type RoundTime struct {
	Number            int
	Outcome           string
	Started, Finished int64
}

func (u Usage) Until(ms int64) Usage {
	ms = max(ms, u.At)
	if u.At != 0 {
		switch u.Mode {
		case "work":
			u.WorkMS += ms - u.At
		case "wait":
			u.WaitMS += ms - u.At
		case "quota":
			u.QuotaMS += ms - u.At
		}
	}
	u.At = ms
	return u
}
